package provider

// Acceptance tests the TerraformMatrix task (build/tfmatrix.tasks.ps1) runs on specific Terraform versions, next to the
// common smoke set: the 1.10 and 1.11 features on their floor versions, and the behavior of a too-old CLI on 1.9.x.
// They skip cleanly without TF_ACC. All need only the plain harness except TestAccTfFloor_writeOnly (swarm manager, -SwarmInit pass).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// skipAtOrAbove skips the test on Terraform CLIs at or above min (the inverse of tfversion.SkipBelow). Its reason
// text deliberately names the Terraform CLI version like the tfversion skips do.
type skipAtOrAbove struct{ min fmt.Stringer }

func (s skipAtOrAbove) CheckTerraformVersion(_ context.Context, req tfversion.CheckTerraformVersionRequest, resp *tfversion.CheckTerraformVersionResponse) {
	if req.TerraformVersion.Core().GreaterThanOrEqual(tfversion.Version1_10_0) {
		resp.Skip = fmt.Sprintf("Terraform CLI version %s is at or above %s: this test only runs on older Terraform, skipping test",
			req.TerraformVersion, s.min)
	}
}

// Terraform 1.10 floor: an ephemeral resource opens and its value reaches a provider block. The same configuration as
// TestAccExecOutputEphemeral, kept separate so the matrix result names the feature.
func TestAccTfFloor_ephemeral(t *testing.T) {
	testAccPreCheck(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccEphemeralFactories(),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_10_0)},
		Steps: []resource.TestStep{{
			Config: `
resource "docker_container" "floor" {
  name    = "tfacc-tffloor-eph"
  image   = "busybox:1.36"
  command = ["sh", "-c", "echo floor > /tmp/v && sleep 3600"]
}

ephemeral "docker_exec_output" "v" {
  container_id = docker_container.floor.id
  command      = ["cat", "/tmp/v"]
}

provider "echo" {
  data = trimspace(ephemeral.docker_exec_output.v.stdout)
}

resource "echo" "v" {}
`,
			Check: resource.TestCheckResourceAttr("echo.v", "data", "floor"),
		}},
	})
}

// Terraform 1.11 floor: a write-only argument (docker_secret data_wo with data_wo_version) reaches the daemon and is in
// neither the state attributes nor the state JSON; bumping data_wo_version replaces the secret (new id), again with no
// value in state. Needs the swarm manager (the -SwarmInit pass; skips otherwise, which the matrix counts as a failure).
func TestAccTfFloor_writeOnly(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t) // skips unless DOCKER_HOST is a swarm manager
	const v1, v2 = "tfacc-floor-wo-sentinel-1", "tfacc-floor-wo-sentinel-2"
	cfg := func(n int, val string) string {
		return fmt.Sprintf(`
resource "docker_secret" "wo" {
  name            = "tfacc-tffloor-wo-%d"
  data_wo         = base64encode(%q)
  data_wo_version = %d
}
`, n, val, n)
	}
	noValue := func(s *terraform.State) error {
		return stateContains(s, v1, v2, base64.StdEncoding.EncodeToString([]byte(v1)), base64.StdEncoding.EncodeToString([]byte(v2)))
	}
	var firstID string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{
			{
				Config: cfg(1, v1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("docker_secret.wo", "id"),
					resource.TestCheckNoResourceAttr("docker_secret.wo", "data_wo"),
					resource.TestCheckResourceAttr("docker_secret.wo", "data_wo_version", "1"),
					noValue,
					func(s *terraform.State) error {
						firstID = s.RootModule().Resources["docker_secret.wo"].Primary.ID
						return nil
					},
				),
			},
			{
				Config: cfg(2, v2),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("docker_secret.wo", plancheck.ResourceActionReplace),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("docker_secret.wo", "data_wo"),
					resource.TestCheckResourceAttr("docker_secret.wo", "data_wo_version", "2"),
					noValue,
					func(s *terraform.State) error {
						if id := s.RootModule().Resources["docker_secret.wo"].Primary.ID; id == "" || id == firstID {
							return fmt.Errorf("secret id %q after the data_wo_version bump equals the first id %q: not replaced", id, firstID)
						}
						return nil
					},
				),
			},
		},
	})
}

// Terraform 1.9: a configuration with an ephemeral block is refused with a clear error. The framework turns that
// parse error into "Error retrieving state" outside any step, where ExpectError cannot see it, so this runs the
// harness Terraform (TF_ACC_TERRAFORM_PATH) directly. Skipped on Terraform 1.10 and newer.
func TestAccTfFloor_ephemeralRejectedOnOldTerraform(t *testing.T) {
	testAccPreCheck(t)
	tf := os.Getenv("TF_ACC_TERRAFORM_PATH")
	if tf == "" {
		t.Skip("TF_ACC_TERRAFORM_PATH not set (the harness exports it): cannot run the Terraform CLI directly")
	}
	vOut, err := exec.Command(tf, "version", "-json").Output()
	if err != nil {
		t.Fatalf("terraform version: %v", err)
	}
	var ver struct {
		Version string `json:"terraform_version"`
	}
	if err := json.Unmarshal(vOut, &ver); err != nil {
		t.Fatalf("terraform version -json: %v", err)
	}
	var maj, min int
	if _, err := fmt.Sscanf(ver.Version, "%d.%d", &maj, &min); err != nil || maj > 1 || (maj == 1 && min >= 10) {
		t.Skipf("Terraform CLI version %s is at or above 1.10.0: this test only runs on older Terraform, skipping test", ver.Version)
	}
	dir := t.TempDir()
	cfg := "ephemeral \"docker_exec_output\" \"v\" {\n  container_id = \"none\"\n  command      = [\"true\"]\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(tf, "init", "-backend=false", "-input=false", "-no-color")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("terraform %s init accepted an ephemeral block:\n%s", ver.Version, out)
	}
	if !regexp.MustCompile(`(?s)Unsupported block type.*Blocks of type "ephemeral" are not expected here`).Match(out) {
		t.Fatalf("terraform %s init failed, but not with the unsupported-block error:\n%s", ver.Version, out)
	}
}

// A real test whose body needs Terraform 1.10. On 1.9.x go test reports it as --- SKIP with the tfversion reason
// ("Terraform CLI version 1.9.8 is below minimum version 1.10.0: skipping test"), which the matrix must classify as a
// tfversion skip. On 1.10 and newer it runs and passes.
func TestAccTfFloor_skippedByTfversion(t *testing.T) {
	testAccPreCheck(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_10_0)},
		Steps: []resource.TestStep{{
			Config: `
resource "docker_network" "floor" {
  name = "tfacc-tffloor-net"
}
`,
			Check: resource.TestCheckResourceAttrSet("docker_network.floor", "id"),
		}},
	})
}
