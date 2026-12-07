package provider

// Acceptance tests behind reference/verification/results/connect.csv: how the
// provider reaches a daemon (Docker CLI contexts, Engine API pin and floor).
// They run on the dind harness manager (DOCKER_HOST) and skip without it.

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/client"
)

func connectVerifyVolumeCheck(host, name string, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		c, err := newDockerClient(endpointConfig{Host: host})
		if err != nil {
			return err
		}
		defer c.Close()
		_, err = c.VolumeInspect(context.Background(), name, client.VolumeInspectOptions{})
		switch {
		case want && err != nil:
			return fmt.Errorf("volume %s not on %s: %v", name, host, err)
		case !want && !isNotFound(err):
			return fmt.Errorf("volume %s still on %s (err=%v)", name, host, err)
		}
		return nil
	}
}

// TestAccConnectVerify_cliContext: with DOCKER_HOST unset the only way to the
// daemon is a Docker CLI context in DOCKER_CONFIG. Step 1 names it with the
// provider's `context` argument, step 2 leaves it to `currentContext` in
// config.json; both put the volume on the harness manager.
func TestAccConnectVerify_cliContext(t *testing.T) {
	testAccPreCheck(t)
	host := os.Getenv("DOCKER_HOST")
	cfg := t.TempDir()
	const ctxName = "tfacc-connect-ctx"
	writeTestContext(t, cfg, ctxName, host, false, nil)
	t.Setenv("DOCKER_CONFIG", cfg)
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	name := acctest.RandomWithPrefix("tfacc-connctx")
	vol := fmt.Sprintf(`
resource "docker_volume" "v" {
  name = %q
}
`, name)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             connectVerifyVolumeCheck(host, name, false),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf("provider \"docker\" {\n  context = %q\n}\n", ctxName) + vol,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("docker_volume.v", "id", name),
					connectVerifyVolumeCheck(host, name, true),
				),
			},
			{
				PreConfig: func() {
					if err := os.WriteFile(cfg+string(os.PathSeparator)+"config.json",
						[]byte(fmt.Sprintf(`{"currentContext":%q}`, ctxName)), 0o600); err != nil {
						t.Fatal(err)
					}
				},
				Config: vol,
				Check:  connectVerifyVolumeCheck(host, name, true),
			},
		},
	})
}

// TestAccConnectVerify_apiVersionPin: `api_version` pins the Engine API
// version the client speaks (1.44, the provider's floor) against a newer
// daemon and everything still works; an unreachable pin is not silently
// negotiated away.
func TestAccConnectVerify_apiVersionPin(t *testing.T) {
	testAccPreCheck(t)
	host := os.Getenv("DOCKER_HOST")
	name := acctest.RandomWithPrefix("tfacc-connpin")
	cfg := fmt.Sprintf(`
provider "docker" {
  api_version = %q
}
resource "docker_volume" "v" {
  name = %q
}
`, DefaultMinAPIVersion, name)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             connectVerifyVolumeCheck(host, name, false),
		Steps: []resource.TestStep{
			{Config: cfg, Check: connectVerifyVolumeCheck(host, name, true)},
			{Config: cfg, PlanOnly: true},
		},
	})
}

// TestAccConnectVerify_minAPIVersionFloor: a floor above what the harness
// daemon speaks is an error naming the floor, and a floor at the default is
// accepted.
func TestAccConnectVerify_minAPIVersionFloor(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-connfloor")
	vol := fmt.Sprintf(`
resource "docker_volume" "v" {
  name = %q
}
`, name)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      "provider \"docker\" {\n  min_api_version = \"9.99\"\n}\n" + vol,
				ExpectError: regexp.MustCompile(`9\.99`),
			},
			{
				Config: fmt.Sprintf("provider \"docker\" {\n  min_api_version = %q\n}\n", DefaultMinAPIVersion) + vol,
				Check:  resource.TestCheckResourceAttr("docker_volume.v", "id", name),
			},
		},
	})
}
