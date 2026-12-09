package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// TestAccMoveFromKreuzwerker47_compose creates a docker_compose project with kreuzwerker/docker v4.7.0, whose state
// carries content_hash (new in 4.7.0), then moves it into this provider with a cross-provider moved block: the plan
// must move it without creating, deleting or replacing it. The 4.6.0 fixtures and TestAccMoveFromKreuzwerker stay.
// Needs Terraform >= 1.8 and registry access.
func TestAccMoveFromKreuzwerker47_compose(t *testing.T) {
	testAccPreCheck(t)
	proj := acctest.RandomWithPrefix("tfacc-mv47")
	dir := t.TempDir()
	file := filepath.ToSlash(filepath.Join(dir, "compose.yaml"))
	if err := os.WriteFile(file, []byte("services:\n  app:\n    image: busybox:1.36\n    command: [\"sleep\", \"3600\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	kw := map[string]resource.ExternalProvider{"kreuzwerker": {Source: "kreuzwerker/docker", VersionConstraint: "4.7.0"}}
	req := `
terraform {
  required_providers {
    kreuzwerker = {
      source  = "kreuzwerker/docker"
      version = "4.7.0"
    }
  }
}
`
	before := req + fmt.Sprintf(`
resource "docker_compose" "c" {
  provider     = kreuzwerker
  project_name = %q
  config_paths = [%q]
}
`, proj, file)
	after := req + fmt.Sprintf(`
moved {
  from = docker_compose.c
  to   = docker_compose.c_moved
}

resource "docker_compose" "c_moved" {
  name  = %q
  files = [%q]
}
`, proj, file)
	hAccTest(t, resource.TestCase{
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_8_0)},
		Steps: []resource.TestStep{
			{
				ExternalProviders: kw,
				Config:            before,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("docker_compose.c", tfjsonpath.New("content_hash"), knownvalue.NotNull()),
				},
			},
			{
				ExternalProviders:        kw,
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Config:                   after,
				ConfigPlanChecks:         resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{kwExpectMovedInPlace{"docker_compose.c_moved"}}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("docker_compose.c_moved", tfjsonpath.New("name"), knownvalue.StringExact(proj)),
				},
			},
		},
	})
}
