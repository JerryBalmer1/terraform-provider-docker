package provider

// Verification lane "auth" (reference/verification/results/auth.csv): registry
// credentials, write-only arguments and ephemeral resources against a real
// registry that requires a login.
//
// The harness registries at TF_ACC_REGISTRY are open, so these tests use the
// harness's standing htpasswd registry (compose service authregistry,
// TF_ACC_AUTH_REGISTRY, user tfacc), which runs in the manager's network
// namespace: the daemon talks to it as 127.0.0.1:12384, which docker treats as
// insecure, like the harness registry. Nothing is faked: the daemon sends the
// credentials the provider resolved and the registry accepts or refuses them.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/moby/moby/client"
)

const (
	authVerifyUser = "tfacc"
	authVerifyPass = "tfacc-s3cret-pw"
	authVerifyDeny = `(?is)unauthorized|authentication required|denied|incorrect username or password|no basic auth`
)

// authVerifyRegistry returns the address of the harness's standing registry that requires a login (compose service
// authregistry, htpasswd file test/harness/auth/htpasswd, TF_ACC_AUTH_REGISTRY), and seeds its repo tfacc/seed with tags
// 1, 2 and 3 through the manager daemon. The registry runs in the manager's network namespace, so the daemon and the
// provider both name it 127.0.0.1:12384, which docker treats as insecure. The seeded local tags are removed when the
// test ends; the registry keeps its content for the harness's lifetime.
func authVerifyRegistry(t *testing.T) string {
	t.Helper()
	testAccPreCheck(t)
	addr := os.Getenv("TF_ACC_AUTH_REGISTRY")
	if addr == "" {
		t.Skip("TF_ACC_AUTH_REGISTRY not set (test/harness authregistry); skipping")
	}
	c := testAccDockerClient(t)
	ctx := context.Background()

	authJSON, _ := json.Marshal(map[string]string{"username": authVerifyUser, "password": authVerifyPass, "serveraddress": addr})
	regAuth := base64.URLEncoding.EncodeToString(authJSON)
	src := hAccImage("busybox:1.36")
	sp, err := c.ImagePull(ctx, src, client.ImagePullOptions{})
	if err == nil {
		err = sp.Wait(ctx)
	}
	if err != nil {
		t.Skipf("cannot pull %s: %v", src, err)
	}
	for _, tag := range []string{"1", "2", "3"} {
		ref := addr + "/tfacc/seed:" + tag
		if _, err := c.ImageTag(ctx, client.ImageTagOptions{Source: src, Target: ref}); err != nil {
			t.Fatalf("tag %s: %v", ref, err)
		}
		t.Cleanup(func() { _, _ = c.ImageRemove(context.Background(), ref, client.ImageRemoveOptions{Force: true}) })
		var last error
		for i := 0; i < 30; i++ { // the registry needs a moment to listen
			push, err := c.ImagePush(ctx, ref, client.ImagePushOptions{RegistryAuth: regAuth})
			if err == nil {
				err = push.Wait(ctx)
			}
			if last = err; err == nil {
				break
			}
			time.Sleep(time.Second)
		}
		if last != nil {
			t.Fatalf("seeding %s with the right credentials: %v", ref, last)
		}
	}
	return addr
}

func authVerifyImageConfig(provider, addr, tag string) string {
	return fmt.Sprintf(`
%s

resource "docker_image" "seed" {
  name = "%s/tfacc/seed:%s"
}
`, provider, addr, tag)
}

func authVerifyConfigJSON(addr, user, pass string) string {
	return fmt.Sprintf(`jsonencode({ auths = { %q = { auth = base64encode("%s:%s") } } })`, addr, user, pass)
}

// Row auth.registry-credentials-from-docker-config-json, and the registry_auth
// password_wo spelling: a pull that only works with the credentials from a docker
// config.json (config_file_content, then config_file) or password_wo; the same pull
// with wrong credentials, and with none, is refused by the registry.
func TestAccAuthRegistryCredentialsConfigJSON(t *testing.T) {
	addr := authVerifyRegistry(t)
	cfgFile := filepath.Join(t.TempDir(), "config.json")
	body, _ := json.Marshal(map[string]any{"auths": map[string]any{addr: map[string]string{
		"auth": base64.StdEncoding.EncodeToString([]byte(authVerifyUser + ":" + authVerifyPass))}}})
	if err := os.WriteFile(cfgFile, body, 0o600); err != nil {
		t.Fatal(err)
	}
	prov := func(inner string) string {
		return fmt.Sprintf("provider \"docker\" {\n  registry_auth {\n    address = %q\n%s\n  }\n}", addr, inner)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{ // wrong password in a config.json: the registry refuses the pull
				PreConfig:   removeLocalForAuth(t, addr),
				Config:      authVerifyImageConfig(prov("    config_file_content = "+authVerifyConfigJSON(addr, authVerifyUser, "wrong-password")), addr, "2"),
				ExpectError: regexp.MustCompile(authVerifyDeny),
			},
			{ // no credentials at all
				Config:      authVerifyImageConfig(prov("    auth_disabled = true"), addr, "2"),
				ExpectError: regexp.MustCompile(authVerifyDeny),
			},
			{ // the right config.json content
				Config: authVerifyImageConfig(prov("    config_file_content = "+authVerifyConfigJSON(addr, authVerifyUser, authVerifyPass)), addr, "1"),
				Check:  resource.TestCheckResourceAttrSet("docker_image.seed", "id"),
			},
			{ // the right config.json file
				Config: authVerifyImageConfig(prov(fmt.Sprintf("    config_file = %q", strings.ReplaceAll(cfgFile, `\`, "/"))), addr, "2"),
				Check:  resource.TestCheckResourceAttrSet("docker_image.seed", "id"),
			},
			{ // password_wo
				Config: authVerifyImageConfig(prov(fmt.Sprintf("    username    = %q\n    password_wo = %q", authVerifyUser, authVerifyPass)), addr, "3"),
				Check:  resource.TestCheckResourceAttrSet("docker_image.seed", "id"),
			},
		},
	})
}

// removeLocalForAuth deletes the seeded tags from the daemon so the next pull must go to the
// registry (the seeding left them in the local store).
func removeLocalForAuth(t *testing.T, addr string) func() {
	return func() {
		c := testAccDockerClient(t)
		for _, tag := range []string{"1", "2", "3"} {
			_, _ = c.ImageRemove(context.Background(), addr+"/tfacc/seed:"+tag, client.ImageRemoveOptions{Force: true})
		}
	}
}

// Row auth.docker-credential-helpers-credsstore-credhelpers: with allow_credential_helpers the
// provider starts docker-credential-<name> (a helper executable on PATH speaking the
// docker credential-helper protocol) for a credHelpers entry and the registry accepts the
// credentials it returns; with the default false the same configuration is refused.
func TestAccAuthCredentialHelperPull(t *testing.T) {
	addr := authVerifyRegistry(t)
	dir := t.TempDir()
	out := fmt.Sprintf(`{"ServerURL":%q,"Username":%q,"Secret":%q}`, addr, authVerifyUser, authVerifyPass)
	var name, script string
	if runtime.GOOS == "windows" {
		name, script = "docker-credential-tfacc.bat", "@echo off\r\nif \"%1\"==\"get\" echo "+out+"\r\n"
	} else {
		name, script = "docker-credential-tfacc", "#!/bin/sh\nif [ \"$1\" = get ]; then cat >/dev/null; echo '"+out+"'; fi\n"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfgContent := fmt.Sprintf(`jsonencode({ credHelpers = { %q = "tfacc" } })`, addr)
	prov := func(allow string) string {
		return fmt.Sprintf(`provider "docker" {
  allow_credential_helpers = %s
  registry_auth {
    address             = %q
    config_file_content = %s
  }
}`, allow, addr, cfgContent)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig:   removeLocalForAuth(t, addr),
				Config:      authVerifyImageConfig(prov("false"), addr, "1"),
				ExpectError: regexp.MustCompile(`allow_credential_helpers`),
			},
			{
				Config: authVerifyImageConfig(prov("true"), addr, "1"),
				Check:  resource.TestCheckResourceAttrSet("docker_image.seed", "id"),
			},
		},
	})
}

// Row auth.ephemeral-registry-login-token-swarm-join-tokens (login): the ephemeral resource
// asks the daemon to log in to a registry that requires it: right password succeeds, wrong fails.
func TestAccAuthRegistryLoginEphemeral(t *testing.T) {
	addr := authVerifyRegistry(t)
	cfg := func(pass string) string {
		return fmt.Sprintf(`
ephemeral "docker_registry_login" "r" {
  server_address = %q
  username       = %q
  password       = %q
}

provider "echo" {
  data = ephemeral.docker_registry_login.r.auth.status
}

resource "echo" "r" {}
`, addr, authVerifyUser, pass)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccEphemeralFactories(),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_10_0)},
		Steps: []resource.TestStep{
			{Config: cfg("wrong-password"), ExpectError: regexp.MustCompile(authVerifyDeny)},
			{Config: cfg(authVerifyPass), Check: resource.TestMatchResourceAttr("echo.r", "data", regexp.MustCompile(`(?i)login succeeded`))},
		},
	})
}

// stateContains reports an error when any resource attribute in state holds one of the needles.
func stateContains(s *terraform.State, needles ...string) error {
	raw, _ := json.Marshal(s)
	for _, n := range needles {
		if n != "" && strings.Contains(string(raw), n) {
			return fmt.Errorf("state contains %q", n)
		}
	}
	return nil
}

// Row auth.write-only-passwords-never-in-state: docker_secret data_wo reaches the daemon (the
// secret exists) and neither the value nor its base64 is in state; data_wo is null.
func TestAccSecretAuthWriteOnlyNotInState(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	const secretValue = "tfacc-wo-sentinel-91827"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_secret" "s" {
  name            = "tfacc-auth-wo"
  data_wo         = base64encode(%q)
  data_wo_version = 1
}
`, secretValue),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("docker_secret.s", "id"),
				resource.TestCheckNoResourceAttr("docker_secret.s", "data_wo"),
				func(s *terraform.State) error {
					return stateContains(s, secretValue, base64.StdEncoding.EncodeToString([]byte(secretValue)))
				},
			),
		}},
	})
}

// Row auth.ephemeral-registry-login-token-swarm-join-tokens (swarm tokens): the join token read by
// the ephemeral resource feeds a write-only argument and is in neither plan nor state.
func TestAccSwarmTokensEphemeralNotInState(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccEphemeralFactories(),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{{
			Config: `
ephemeral "docker_swarm_tokens" "t" {}

resource "docker_secret" "s" {
  name            = "tfacc-auth-eph"
  data_wo         = base64encode(ephemeral.docker_swarm_tokens.t.worker)
  data_wo_version = 1
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrSet("docker_secret.s", "id"),
				func(s *terraform.State) error {
					// "SWMTKN" and its base64 prefix
					return stateContains(s, "SWMTKN", "U1dNVEtO")
				},
			),
		}},
	})
}
