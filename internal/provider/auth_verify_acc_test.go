package provider

// Verification lane "auth" (reference/verification/results/auth.csv): registry
// credentials, write-only arguments and ephemeral resources against a real
// registry that requires a login.
//
// The harness registries are open, so these tests start a registry:2 with
// htpasswd on the manager daemon itself, in the manager's network namespace
// (host networking inside the dind node). The daemon talks to it as
// 127.0.0.1:<port>, which docker treats as insecure, like the harness registry.
// Nothing is faked: the daemon sends the credentials the provider resolved and
// the registry accepts or refuses them.

import (
	"archive/tar"
	"bytes"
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
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"golang.org/x/crypto/bcrypt"
)

const (
	authVerifyUser = "tfacc"
	authVerifyPass = "tfacc-s3cret-pw"
	authVerifyDeny = `(?is)unauthorized|authentication required|denied|incorrect username or password|no basic auth`
)

// authVerifyRegistry starts a registry:2 that requires authVerifyUser /
// authVerifyPass on the manager daemon, seeds repo tfacc/seed with tags 1, 2 and
// 3, and returns its address. The container and the seeded images are removed
// when the test ends.
func authVerifyRegistry(t *testing.T, port int) string {
	t.Helper()
	testAccPreCheck(t)
	c := testAccDockerClient(t)
	ctx := context.Background()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	name := fmt.Sprintf("tfacc-auth-reg-%d", port)

	pull, err := c.ImagePull(ctx, "registry:2", client.ImagePullOptions{})
	if err != nil {
		t.Skipf("cannot pull registry:2 on the daemon: %v", err)
	}
	if err := pull.Wait(ctx); err != nil {
		t.Skipf("cannot pull registry:2 on the daemon: %v", err)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(authVerifyPass), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	htpasswd := fmt.Sprintf("%s:%s\n", authVerifyUser, hash)
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	_ = tw.WriteHeader(&tar.Header{Name: "auth/", Typeflag: tar.TypeDir, Mode: 0o755})
	_ = tw.WriteHeader(&tar.Header{Name: "auth/htpasswd", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(htpasswd))})
	_, _ = tw.Write([]byte(htpasswd))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	_, _ = c.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true})
	created, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image: "registry:2",
			Env: []string{
				"REGISTRY_HTTP_ADDR=" + addr,
				"REGISTRY_AUTH=htpasswd",
				"REGISTRY_AUTH_HTPASSWD_REALM=tfacc",
				"REGISTRY_AUTH_HTPASSWD_PATH=/auth/htpasswd",
			},
		},
		HostConfig: &container.HostConfig{NetworkMode: "host"},
	})
	if err != nil {
		t.Fatalf("creating the registry container: %v", err)
	}
	t.Cleanup(func() {
		_, _ = c.ContainerRemove(context.Background(), created.ID, client.ContainerRemoveOptions{Force: true})
	})
	if _, err := c.CopyToContainer(ctx, created.ID, client.CopyToContainerOptions{DestinationPath: "/", Content: &tarBuf}); err != nil {
		t.Fatalf("copying htpasswd: %v", err)
	}
	if _, err := c.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatalf("starting the registry: %v", err)
	}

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
	addr := authVerifyRegistry(t, 12391)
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
	addr := authVerifyRegistry(t, 12392)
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
	addr := authVerifyRegistry(t, 12393)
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
