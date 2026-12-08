package provider

// Verification lane "compose" (reference/verification/results/compose.csv): one acceptance test per row that no
// existing TestAcc covers. Each runs against the dind harness daemon (DOCKER_HOST) and, where the row compares with
// the compose CLI, against the pinned compose binary (TF_ACC_COMPOSE_CLI). A test asserts what the compose CLI does;
// a failure is a row recorded as fail, not a flaky test (known issues are named in each comment).
//
// Run: pwsh -NoProfile -File test/harness/Invoke-E2E.ps1 -Run 'TestAccComposeVerify' -Timeout 30m

import (
	"archive/tar"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/moby/moby/client"
)

func composeVerifyRemoveProject(t *testing.T, project string) {
	t.Helper()
	c := testAccDockerClient(t)
	ctx := context.Background()
	f := client.Filters{}.Add("label", composeLabelProject+"="+project)
	if res, err := c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: f}); err == nil {
		for _, it := range res.Items {
			_, _ = c.ContainerRemove(ctx, it.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		}
	}
}

func composeVerifyProjectContainers(ctx context.Context, c *client.Client, project string) ([]string, error) {
	res, err := c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", composeLabelProject+"="+project)})
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, it := range res.Items {
		ids = append(ids, it.ID)
	}
	return ids, nil
}

// composeVerifyCLI writes content as the project file in a temp dir and returns a runner for the compose binary.
func composeVerifyCLI(t *testing.T, project, content string) (run func(args ...string) (string, error)) {
	t.Helper()
	bin := os.Getenv("TF_ACC_COMPOSE_CLI")
	if bin == "" {
		t.Skip("TF_ACC_COMPOSE_CLI is not set (source test/harness/.env)")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, composeContentFilename), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := composeParityCase{Project: project}
	return func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		return composeParityCLI(ctx, bin, dir, cs, args...)
	}
}

// Row compose.compose-project-as-a-resource-no-compose-cli-needed: a project applies, re-plans empty and destroys
// with no docker, docker-compose or compose plugin on PATH.
func TestAccComposeVerifyNoCLI(t *testing.T) {
	testAccPreCheck(t)
	tf := os.Getenv("TF_ACC_TERRAFORM_PATH")
	if tf == "" {
		p, err := exec.LookPath("terraform")
		if err != nil {
			t.Skip("no terraform binary found (TF_ACC_TERRAFORM_PATH)")
		}
		tf = p
	}
	// PATH holds only a directory with a copy of the terraform binary.
	bindir := t.TempDir()
	data, err := os.ReadFile(tf)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(bindir, filepath.Base(tf))
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_ACC_TERRAFORM_PATH", dst)
	t.Setenv("PATH", bindir)
	for _, n := range []string{"docker", "docker-compose", "podman", "nerdctl"} {
		if p, err := exec.LookPath(n); err == nil {
			t.Fatalf("%s still on PATH: %s", n, p)
		}
	}
	t.Cleanup(func() { composeVerifyRemoveProject(t, "tfacc-vnocli") })
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
resource "docker_compose" "v" {
  name    = "tfacc-vnocli"
  content = <<-EOT
    services:
      web:
        image: busybox:1.36
        command: ["sleep", "3600"]
  EOT
}
`,
			Check: func(*terraform.State) error {
				ids, err := composeVerifyProjectContainers(context.Background(), testAccDockerClient(t), "tfacc-vnocli")
				if err != nil || len(ids) != 1 {
					return fmt.Errorf("containers %v %v", ids, err)
				}
				return nil
			},
		}},
		CheckDestroy: func(*terraform.State) error {
			ids, err := composeVerifyProjectContainers(context.Background(), testAccDockerClient(t), "tfacc-vnocli")
			if err != nil || len(ids) != 0 {
				return fmt.Errorf("containers left %v %v", ids, err)
			}
			return nil
		},
	})
}

const composeVerifyOOB = `
resource "docker_compose" "v" {
  name    = "tfacc-voob"
  content = <<-EOT
    services:
      web:
        image: busybox:1.36
        command: ["sleep", "3600"]
  EOT
}
`

// Row compose.detects-out-of-band-changes-to-the-project: a container removed by hand shows in the next plan as an
// update, and apply recreates it; a stopped one too.
func TestAccComposeVerifyOutOfBand(t *testing.T) {
	testAccPreCheck(t)
	ctx := context.Background()
	t.Cleanup(func() { composeVerifyRemoveProject(t, "tfacc-voob") })
	webID := func() string {
		ids, err := composeVerifyProjectContainers(ctx, testAccDockerClient(t), "tfacc-voob")
		if err != nil || len(ids) != 1 {
			t.Fatalf("containers %v %v", ids, err)
		}
		return ids[0]
	}
	var first string
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: composeVerifyOOB, Check: func(*terraform.State) error { first = webID(); return nil }},
			{
				PreConfig: func() {
					if _, err := testAccDockerClient(t).ContainerRemove(ctx, first, client.ContainerRemoveOptions{Force: true}); err != nil {
						t.Fatal(err)
					}
				},
				Config:             composeVerifyOOB,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: composeVerifyOOB,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("docker_compose.v", plancheck.ResourceActionUpdate),
				}},
				Check: func(*terraform.State) error {
					if id := webID(); id == first {
						return fmt.Errorf("container not recreated")
					}
					return nil
				},
			},
			{
				PreConfig: func() {
					if _, err := testAccDockerClient(t).ContainerStop(ctx, webID(), client.ContainerStopOptions{}); err != nil {
						t.Fatal(err)
					}
				},
				Config:             composeVerifyOOB,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// Row compose.models-docker-model-runner: a project with models and a service binding applies; the models are
// recorded in the `models` output; no model is pulled or run and the binding adds no environment variable.
func TestAccComposeVerifyModels(t *testing.T) {
	testAccPreCheck(t)
	t.Cleanup(func() { composeVerifyRemoveProject(t, "tfacc-vmodels") })
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
resource "docker_compose" "v" {
  name    = "tfacc-vmodels"
  content = <<-EOT
    services:
      app:
        image: busybox:1.36
        command: ["sleep", "3600"]
        models:
          llm:
            endpoint_var: LLM_URL
            model_var: LLM_MODEL
    models:
      llm:
        model: ai/smollm2
        context_size: 4096
  EOT
}
`,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttrSet("docker_compose.v", "models.%"),
				func(*terraform.State) error {
					ctx := context.Background()
					c := testAccDockerClient(t)
					ids, err := composeVerifyProjectContainers(ctx, c, "tfacc-vmodels")
					if err != nil || len(ids) != 1 {
						return fmt.Errorf("containers %v %v", ids, err)
					}
					insp, err := c.ContainerInspect(ctx, ids[0], client.ContainerInspectOptions{})
					if err != nil {
						return err
					}
					for _, e := range insp.Container.Config.Env {
						if strings.HasPrefix(e, "LLM_URL=") || strings.HasPrefix(e, "LLM_MODEL=") {
							return fmt.Errorf("model binding variable set: %s", e)
						}
					}
					return nil
				},
			),
		}},
	})
}

// Row compose.watch-develop: develop.watch is accepted and ignored: the project applies, the container runs and
// the next plan is empty. (Nothing syncs files: the provider has no watcher.)
func TestAccComposeVerifyDevelop(t *testing.T) {
	testAccPreCheck(t)
	t.Cleanup(func() { composeVerifyRemoveProject(t, "tfacc-vdevelop") })
	dir := filepath.ToSlash(t.TempDir())
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_compose" "v" {
  name    = "tfacc-vdevelop"
  content = <<-EOT
    services:
      web:
        image: busybox:1.36
        command: ["sleep", "3600"]
        develop:
          watch:
            - action: sync
              path: %s
              target: /app
  EOT
}
`, dir),
			Check: func(*terraform.State) error {
				ids, err := composeVerifyProjectContainers(context.Background(), testAccDockerClient(t), "tfacc-vdevelop")
				if err != nil || len(ids) != 1 {
					return fmt.Errorf("containers %v %v", ids, err)
				}
				return nil
			},
		}},
	})
}

// Row compose.publish-app: docker_compose_publish has no `app` argument (compose publish --app), so a config that
// sets it is rejected at validate.
func TestAccComposeVerifyPublishApp(t *testing.T) {
	testAccPreCheck(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		Steps: []resource.TestStep{{
			Config: `
action "docker_compose_publish" "v" {
  config {
    name       = "tfacc-vpub"
    content    = "services: {web: {image: busybox}}"
    repository = "127.0.0.1:12380/tfacc/vpub:1"
    app        = true
  }
}
`,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`(?s)Unsupported argument.*app|app.*not expected`),
		}},
	})
}

// Row compose.build-ssh-entry-with-a-path. A build.ssh entry with a path keeps the structured `project` output, like
// compose (docker compose config renders the service): the services are there and the entry is a list item "id=path".
func TestAccComposeVerifyBuildSSHPath(t *testing.T) {
	testAccPreCheck(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
data "docker_compose_config" "v" {
  name    = "tfacc-vssh"
  content = <<-EOT
    services:
      web:
        build:
          context: .
          ssh:
            - default=/home/me/.ssh/id_ed25519
  EOT
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.docker_compose_config.v", "project.name", "tfacc-vssh"),
				resource.TestCheckResourceAttr("data.docker_compose_config.v", "project.services.web.build.ssh.#", "1"),
				resource.TestCheckResourceAttr("data.docker_compose_config.v", "project.services.web.build.ssh.0", "default=/home/me/.ssh/id_ed25519"),
			),
		}},
	})
}

// Row compose.pre-start-with-per-replica. compose rejects pre_start with per_replica: true at up ("per_replica is not yet
// supported; remove per_replica or set it to false"); docker_compose rejects it with the same message and creates nothing.
func TestAccComposeVerifyPreStartPerReplica(t *testing.T) {
	testAccPreCheck(t)
	content := hAccConfig(`services:
  web:
    image: busybox:1.36
    command: ["sleep", "3600"]
    deploy: {replicas: 2}
    pre_start:
      - command: ["sh", "-c", "true"]
        per_replica: true
`)
	run := composeVerifyCLI(t, "tfacc-vpsr-cli", content)
	t.Cleanup(func() { composeVerifyRemoveProject(t, "tfacc-vpsr-cli"); composeVerifyRemoveProject(t, "tfacc-vpsr") })
	out, err := run("up", "--detach", "--quiet-pull")
	_, _ = run("down", "--volumes", "--remove-orphans")
	if err == nil || !strings.Contains(out, "per_replica") {
		t.Skipf("the compose CLI did not reject per_replica, so there is no reference: err=%v out=%s", err, out)
	}
	t.Logf("compose CLI: %s", strings.TrimSpace(out))
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      fmt.Sprintf("resource \"docker_compose\" \"v\" {\n  name    = \"tfacc-vpsr\"\n  content = <<-EOT\n%sEOT\n}\n", content),
			ExpectError: regexp.MustCompile(`(?s)pre_start\[0\]: per_replica\s+is\s+not\s+yet\s+supported;\s+remove\s+per_replica\s+or\s+set\s+it\s+to\s+false`),
		}},
		CheckDestroy: func(*terraform.State) error {
			ids, err := composeVerifyProjectContainers(context.Background(), testAccDockerClient(t), "tfacc-vpsr")
			if err != nil {
				return err
			}
			if len(ids) != 0 {
				return fmt.Errorf("containers left by the rejected project: %v", ids)
			}
			return nil
		},
	})
}

// Row compose.use-api-socket. use_api_socket always mounts the Engine socket; DOCKER_CONFIG and the config file are added
// only when the host has registry credentials and the service does not set DOCKER_CONFIG. The environment, the config
// file mode and com.docker.compose.config-hash of docker_compose must equal the compose CLI's in each case (DOCKER_CONFIG
// points at a temporary directory so the host's own credentials do not matter).
func TestAccComposeVerifyUseAPISocket(t *testing.T) {
	testAccPreCheck(t)
	ctx := context.Background()
	auths := `{"auths":{"registry.example.test":{"auth":"` + base64.StdEncoding.EncodeToString([]byte("u:p")) + `"}}}`
	const setEnv = "    environment: {DOCKER_CONFIG: /cfg}\n"
	for name, tc := range map[string]struct {
		config, env string
		wantConfig  bool
	}{
		"no credentials":      {`{}`, "", false},
		"credentials":         {auths, "", true},
		"DOCKER_CONFIG set":   {auths, setEnv, false},
		"set, no credentials": {`{}`, setEnv, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("DOCKER_CONFIG", dir)
			const project = "tfacc-vsock"
			content := hAccConfig("services:\n  web:\n    image: busybox:1.36\n    command: [\"sleep\", \"3600\"]\n    use_api_socket: true\n" + tc.env)
			run := composeVerifyCLI(t, project, content)
			t.Cleanup(func() { composeVerifyRemoveProject(t, project) })
			c := testAccDockerClient(t)
			inspect := func() (hash string, env []string, mode int64) {
				ids, err := composeVerifyProjectContainers(ctx, c, project)
				if err != nil || len(ids) != 1 {
					t.Fatalf("containers %v %v", ids, err)
				}
				insp, err := c.ContainerInspect(ctx, ids[0], client.ContainerInspectOptions{})
				if err != nil {
					t.Fatal(err)
				}
				mode = -1
				if rc, err := c.CopyFromContainer(ctx, ids[0], client.CopyFromContainerOptions{SourcePath: composeAPISocketConfig}); err == nil {
					hdr, _ := tar.NewReader(rc.Content).Next()
					_ = rc.Content.Close()
					if hdr != nil {
						mode = hdr.Mode & 0o777
					}
				}
				return insp.Container.Config.Labels["com.docker.compose.config-hash"], insp.Container.Config.Env, mode
			}
			if out, err := run("up", "--detach", "--quiet-pull"); err != nil {
				_, _ = run("down", "--volumes", "--remove-orphans")
				t.Skipf("compose up failed, no reference: %v\n%s", err, out)
			}
			cliHash, cliEnv, cliMode := inspect()
			_, _ = run("down", "--volumes", "--remove-orphans")
			has := func(e []string) bool { return slices.Contains(e, "DOCKER_CONFIG="+composeAPISocketDir) }
			if has(cliEnv) != tc.wantConfig {
				t.Fatalf("compose CLI: DOCKER_CONFIG=%s present %v, expected %v: the reference changed", composeAPISocketDir, has(cliEnv), tc.wantConfig)
			}
			hAccTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: fmt.Sprintf("resource \"docker_compose\" \"v\" {\n  name    = %q\n  content = <<-EOT\n%sEOT\n}\n", project, content),
					Check: func(*terraform.State) error {
						h, env, mode := inspect()
						if has(env) != has(cliEnv) || h != cliHash || mode != cliMode {
							return fmt.Errorf("docker_compose differs from the compose CLI: DOCKER_CONFIG %v (CLI %v), config-hash equal %v, config.json mode %o (CLI %o)",
								has(env), has(cliEnv), h == cliHash, mode, cliMode)
						}
						if tc.wantConfig && mode != 0o600 {
							return fmt.Errorf("config.json mode %o, want 600", mode)
						}
						return nil
					},
				}},
			})
		})
	}
}
