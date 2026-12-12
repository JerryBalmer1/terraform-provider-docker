package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/client"
)

// iGpuPrefix names every object the GPU tests create. Like TestAccNpipeSmoke they talk to Docker Desktop directly
// (the documented exception to "acceptance runs go through the dind harness": dind has no GPU) and never touch
// anything outside this prefix.
const iGpuPrefix = "tfacc-gpu-"

// Environment of the GPU tests. TF_ACC=1 and TF_ACC_GPU=1 gate them (the GpuMatrix task sets both). The task also
// passes the GPU's UUID and name from the host's nvidia-smi; without them the tests fall back to index "0" and
// skip the name check.
const (
	iGpuImageEnv = "TF_ACC_GPU_IMAGE" // image that must already be present (the task pulls it); default ubuntu
	iGpuUUIDEnv  = "TF_ACC_GPU_UUID"
	iGpuNameEnv  = "TF_ACC_GPU_NAME"
)

// iGpuRejectedMarker prefixes the skip reason of a request the daemon refused; the GpuMatrix task classifies such a
// test as status=rejected-by-daemon and copies the text after the marker verbatim into the results note.
const iGpuRejectedMarker = "REJECTED-BY-DAEMON: "

// iGpuSetup gates a GPU test and returns a client on the default Docker Desktop endpoint, the image and the host.
// It skips when the daemon is unreachable, lists no nvidia runtime, or the image is not present.
func iGpuSetup(t *testing.T) (*client.Client, string, string) {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC not set; skipping acceptance test")
	}
	if os.Getenv("TF_ACC_GPU") != "1" {
		t.Skip("TF_ACC_GPU=1 not set; skipping the Docker Desktop GPU tests")
	}
	host := ""
	if runtime.GOOS == "windows" {
		host = iNpipeHost
		t.Setenv("DOCKER_HOST", host)
	}
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_CONTEXT", "")
	c, err := newDockerClient(endpointConfig{Host: host})
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	ctx := context.Background()
	if _, err := c.Ping(ctx, client.PingOptions{}); err != nil {
		t.Skipf("Docker Desktop is not reachable: %v", err)
	}
	info, err := c.Info(ctx, client.InfoOptions{})
	if err != nil {
		t.Fatalf("docker info: %v", err)
	}
	if _, ok := info.Info.Runtimes["nvidia"]; !ok {
		t.Skip("docker info lists no nvidia runtime; skipping (not applicable)")
	}
	image := os.Getenv(iGpuImageEnv)
	if image == "" {
		image = "ubuntu"
	}
	if _, err := c.ImageInspect(ctx, image); err != nil {
		t.Skipf("image %s is not present (%v); pull it once or set %s. The test does not pull.", image, err, iGpuImageEnv)
	}
	return c, image, host
}

// iGpuRegisterCleanup removes the named containers at the end and fails on any tfacc-gpu-* container left behind.
func iGpuRegisterCleanup(t *testing.T, c *client.Client, names ...string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		for _, n := range names {
			if !strings.HasPrefix(n, iGpuPrefix) {
				t.Errorf("refusing to remove %q: not a %s name", n, iGpuPrefix)
				continue
			}
			if _, err := c.ContainerRemove(ctx, n, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !isNotFound(err) {
				t.Logf("cleanup container %s: %v", n, err)
			}
		}
		res, err := c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("name", iGpuPrefix)})
		if err != nil {
			t.Errorf("list leftovers: %v", err)
			return
		}
		for _, ct := range res.Items {
			for _, n := range ct.Names {
				if strings.HasPrefix(strings.TrimPrefix(n, "/"), iGpuPrefix) {
					t.Errorf("tfacc-gpu-* container left on Docker Desktop: %s", n)
				}
			}
		}
	})
}

func iGpuCheckDestroy(c *client.Client) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "docker_container" {
				continue
			}
			if _, err := c.ContainerInspect(context.Background(), rs.Primary.ID, client.ContainerInspectOptions{}); !isNotFound(err) {
				return fmt.Errorf("container %s still exists (%v)", rs.Primary.ID, err)
			}
		}
		return nil
	}
}

func iGpuProviderBlock(host string) string {
	if host == "" {
		return ""
	}
	return fmt.Sprintf("provider \"docker\" {\n  host = %q\n}\n", host)
}

// TestAccGpu_runsNvidiaSmi: gpus = "all" gives a container in which nvidia-smi -L exits 0 and prints the GPU.
//
// Gated by TF_ACC=1 and TF_ACC_GPU=1 (task: Invoke-Build GpuMatrix).
func TestAccGpu_runsNvidiaSmi(t *testing.T) {
	c, image, host := iGpuSetup(t)
	name := acctest.RandomWithPrefix(iGpuPrefix + "smi")
	iGpuRegisterCleanup(t, c, name)
	checks := []resource.TestCheckFunc{
		resource.TestCheckResourceAttr("docker_container.c", "exit_code", "0"),
		resource.TestMatchResourceAttr("docker_container.c", "logs", regexp.MustCompile(`GPU 0: .*NVIDIA`)),
	}
	if gpu := os.Getenv(iGpuNameEnv); gpu != "" {
		checks = append(checks, resource.TestMatchResourceAttr("docker_container.c", "logs", regexp.MustCompile(regexp.QuoteMeta(gpu))))
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             iGpuCheckDestroy(c),
		Steps: []resource.TestStep{{
			Config: iGpuProviderBlock(host) + fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = %q
  gpus    = "all"
  command = ["nvidia-smi", "-L"]
  state   = "exited"
}
`, name, image),
			Check: resource.ComposeAggregateTestCheckFunc(checks...),
		}},
	})
}

// TestAccGpu_deviceIDsKept: a device_requests block with driver nvidia and device_ids keeps every ID: state equals the
// daemon's inspect (HostConfig.DeviceRequests) after apply and after a refresh. The machine has one GPU, so only one
// ID could be exercised; the ordering and multi-ID claim stays covered by the unit test only.
func TestAccGpu_deviceIDsKept(t *testing.T) {
	c, image, host := iGpuSetup(t)
	id := os.Getenv(iGpuUUIDEnv)
	if id == "" {
		id = "0"
	}
	t.Logf("only one GPU ID could be exercised: %q", id)
	name := acctest.RandomWithPrefix(iGpuPrefix + "ids")
	iGpuRegisterCleanup(t, c, name)

	same := func(*terraform.State) error {
		res, err := c.ContainerInspect(context.Background(), name, client.ContainerInspectOptions{})
		if err != nil {
			return fmt.Errorf("inspect %s: %w", name, err)
		}
		reqs := res.Container.HostConfig.DeviceRequests
		if len(reqs) != 1 {
			return fmt.Errorf("daemon reports %d device requests, want 1: %+v", len(reqs), reqs)
		}
		if reqs[0].Driver != "nvidia" || len(reqs[0].DeviceIDs) != 1 || reqs[0].DeviceIDs[0] != id {
			return fmt.Errorf("daemon device request = %+v, want driver nvidia and device_ids [%s]", reqs[0], id)
		}
		t.Logf("inspect device request: %+v", reqs[0])
		return nil
	}
	check := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr("docker_container.c", "device_requests.#", "1"),
		resource.TestCheckResourceAttr("docker_container.c", "device_requests.0.driver", "nvidia"),
		resource.TestCheckResourceAttr("docker_container.c", "device_requests.0.device_ids.#", "1"),
		resource.TestCheckResourceAttr("docker_container.c", "device_requests.0.device_ids.0", id),
		same,
	)
	cfg := iGpuProviderBlock(host) + fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = %q
  command = ["sleep", "600"]

  device_requests {
    driver       = "nvidia"
    device_ids   = [%q]
    capabilities = [["gpu"]]
  }
}
`, name, image, id)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             iGpuCheckDestroy(c),
		Steps: []resource.TestStep{
			{Config: cfg, Check: check},
			{RefreshState: true, Check: check},
			{Config: cfg, PlanOnly: true},
		},
	})
}

// TestAccGpu_cdiRequest: a CDI device request (driver "cdi", device ID nvidia.com/gpu=all). Passes when the daemon
// accepts it and nvidia-smi runs. When the daemon refuses it, the test skips with iGpuRejectedMarker plus the daemon's
// verbatim message; GpuMatrix records that as status=rejected-by-daemon. It never fakes a pass.
func TestAccGpu_cdiRequest(t *testing.T) {
	c, image, host := iGpuSetup(t)
	name := acctest.RandomWithPrefix(iGpuPrefix + "cdi")
	iGpuRegisterCleanup(t, c, name)
	rejected := ""
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             iGpuCheckDestroy(c),
		ErrorCheck: func(err error) error {
			if err != nil && strings.Contains(err.Error(), "Error response from daemon") {
				rejected = strings.Join(strings.Fields(err.Error()), " ")
				return nil
			}
			return err
		},
		Steps: []resource.TestStep{{
			Config: iGpuProviderBlock(host) + fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = %q
  command = ["nvidia-smi", "-L"]
  state   = "exited"

  device_requests {
    driver     = "cdi"
    device_ids = ["nvidia.com/gpu=all"]
  }
}
`, name, image),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("docker_container.c", "exit_code", "0"),
				resource.TestMatchResourceAttr("docker_container.c", "logs", regexp.MustCompile(`GPU 0: .*NVIDIA`)),
			),
		}},
	})
	if rejected != "" {
		t.Skipf("%s%s", iGpuRejectedMarker, rejected)
	}
}
