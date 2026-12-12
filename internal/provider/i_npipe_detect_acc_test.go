package provider

import (
	"fmt"
	"os"
	"runtime"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccNpipeDetect proves Windows host detection against a real pipe: with
// nothing naming a host (no `host`, DOCKER_HOST, DOCKER_CONTEXT, current
// context, TLS variables), the provider must pick the Docker Desktop pipe and
// docker_version must say which rule chose it.
//
// Like TestAccNpipeSmoke this is a documented exception to "acceptance runs
// go through the dind harness": it talks to Docker Desktop directly over the
// named pipe. Unlike the smoke test it creates NOTHING on the daemon: only the
// read-only docker_version data source (GET /_ping, /version, /info) runs.
//
// Gated by TF_ACC=1 and TF_ACC_NPIPE=1; skips on non-Windows hosts. Run:
//
//	TF_ACC=1 TF_ACC_NPIPE=1 go test -run TestAccNpipeDetect ./internal/provider -timeout 15m -count=1 -v
func TestAccNpipeDetect(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC not set; skipping acceptance test")
	}
	if os.Getenv("TF_ACC_NPIPE") != "1" {
		t.Skip("TF_ACC_NPIPE=1 not set; skipping the Docker Desktop npipe detection test")
	}
	if runtime.GOOS != "windows" {
		t.Skip("npipe:// is a Windows transport; skipping on " + runtime.GOOS)
	}
	// Nothing may name a host: clear every input of resolveEndpoint and point
	// DOCKER_CONFIG at an empty directory so no currentContext applies.
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_CONFIG", t.TempDir())

	wantHost := hostDockerDesktopPipe
	wantSource := hostSourceDetected("the Docker Desktop named pipe " + hostDockerDesktopPipe)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
provider "docker" {}

data "docker_version" "v" {}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttrWith("data.docker_version.v", "engine_host", func(got string) error {
					if got == hostPodmanWindowsPipe {
						return fmt.Errorf("detection chose the Podman machine pipe %s, not the Docker Desktop pipe %s: "+
							"Docker Desktop did not answer /_ping, or a Podman machine is running too", got, wantHost)
					}
					if got != wantHost {
						return fmt.Errorf("engine_host = %q, want %q", got, wantHost)
					}
					return nil
				}),
				resource.TestCheckResourceAttrWith("data.docker_version.v", "engine_host_source", func(got string) error {
					if got != wantSource {
						return fmt.Errorf("engine_host_source = %q, want %q", got, wantSource)
					}
					return nil
				}),
			),
		}},
	})
}

// TestINpipeDetectSkips: without TF_ACC_NPIPE the detection test must skip,
// never dial Docker Desktop. Runs in the unit suite.
func TestINpipeDetectSkips(t *testing.T) {
	t.Setenv("TF_ACC_NPIPE", "")
	t.Setenv("TF_ACC", "1")
	skipped := false
	ran := t.Run("inner", func(t *testing.T) {
		defer func() { skipped = t.Skipped() }()
		TestAccNpipeDetect(t)
	})
	if !ran || !skipped {
		t.Fatalf("detect test without TF_ACC_NPIPE: passed=%v skipped=%v, want a skip", ran, skipped)
	}
}
