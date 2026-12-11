package provider

// Acceptance tests behind reference/verification/results/container.csv. Run on the dind harness manager. Every test
// ends with the framework's empty post-apply plan, so "no diff" is part of each proof.

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/api/types/blkiodev"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// TestAccContainerVerify_macAddress: a per-network mac_address lands on the endpoint and stays out of the diff.
func TestAccContainerVerify_macAddress(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-vmac")
	const mac = "02:42:ac:15:00:42"
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_network" "n" {
  name = "%[1]s-net"
}

resource "docker_container" "c" {
  name    = %[1]q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  networks = {
    (docker_network.n.name) = {
      mac_address = %[2]q
    }
  }
}
`, name, mac),
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				for _, ep := range insp.NetworkSettings.Networks {
					if strings.EqualFold(fmt.Sprint(ep.MacAddress), mac) {
						return nil
					}
				}
				return fmt.Errorf("mac %s not applied: %+v", mac, insp.NetworkSettings.Networks)
			},
		}},
	})
}

// TestAccContainerVerify_oomAndDeviceCgroupRules: oom_score_adj and device_cgroup_rules reach HostConfig.
func TestAccContainerVerify_oomAndDeviceCgroupRules(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-voom")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name                = %q
  image               = "busybox:1.36"
  command             = ["sleep", "3600"]
  oom_score_adj       = 300
  device_cgroup_rules = ["c 1:3 mr", "a 7:* rmw"]
}
`, name),
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				hc := insp.HostConfig
				if hc.OomScoreAdj != 300 || strings.Join(hc.DeviceCgroupRules, ",") != "c 1:3 mr,a 7:* rmw" {
					return fmt.Errorf("OomScoreAdj=%d DeviceCgroupRules=%v", hc.OomScoreAdj, hc.DeviceCgroupRules)
				}
				return nil
			},
		}},
	})
}

// TestAccContainerVerify_filesOwner: a files block with uid, gid and mode: stat inside the container (a one-shot
// state=exited run) reports them.
func TestAccContainerVerify_filesOwner(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-vown")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["stat", "-c", "OWNER=%%u:%%g:%%a", "/etc/f.conf"]
  state   = "exited"
  files {
    path    = "/etc/f.conf"
    content = "hello"
    mode    = "0640"
    uid     = 1234
    gid     = 5678
  }
}
`, name),
			Check: resource.TestMatchResourceAttr("docker_container.c", "logs", regexp.MustCompile(`OWNER=1234:5678:640`)),
		}},
	})
}

// TestAccContainerVerify_filesMissingParents: a files block whose parent directories are not in the image creates them
// (root-owned, 0755), while the file keeps its own uid, gid and mode and an existing directory (/etc) is left alone.
// Stat inside the container (a one-shot state=exited run) reports each.
func TestAccContainerVerify_filesMissingParents(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-vpar")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sh", "-c", "stat -c 'F=%%n:%%u:%%g:%%a:%%F' /tfacc-new /tfacc-new/app /tfacc-new/app/x /etc /etc/tfacc.conf"]
  state   = "exited"
  files {
    path    = "/tfacc-new/app/x"
    content = "hello"
    mode    = "0640"
    uid     = 1234
    gid     = 5678
  }
  files {
    path    = "/etc/tfacc.conf"
    content = "in an existing directory"
  }
}
`, name),
			Check: resource.TestMatchResourceAttr("docker_container.c", "logs", regexp.MustCompile(`(?s)`+
				`F=/tfacc-new:0:0:755:directory.*`+
				`F=/tfacc-new/app:0:0:755:directory.*`+
				`F=/tfacc-new/app/x:1234:5678:640:regular file.*`+
				`F=/etc:0:0:755:directory.*`+
				`F=/etc/tfacc.conf:0:0:644:regular file`)),
		}},
	})
}

// TestAccContainerVerify_minimalRefreshClean: a container with only name and image has no unset optional field
// that shows up in a refresh-only plan or a normal plan afterwards.
func TestAccContainerVerify_minimalRefreshClean(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-vmin")
	cfg := fmt.Sprintf(`
resource "docker_container" "c" {
  name  = %q
  image = "nginx:alpine"
}
`, name)
	clean := resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
		PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg, ConfigPlanChecks: clean},
			{RefreshState: true},
			{Config: cfg, PlanOnly: true},
		},
	})
}

// TestAccContainerVerify_blkio: blkio_weight changes in place; blkio_weight_device is accepted by the daemon and a
// change to it is planned as a replacement. Skips when the daemon has no block IO weight support.
func TestAccContainerVerify_blkio(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-vblk")
	verifyBlkioProbe(t)
	cfg := func(weight int, devWeight int) string {
		return fmt.Sprintf(`
resource "docker_container" "c" {
  name         = %q
  image        = "busybox:1.36"
  command      = ["sleep", "3600"]
  blkio_weight = %d
  blkio_weight_device {
    path   = "/dev/null"
    weight = %d
  }
}
`, name, weight, devWeight)
	}
	var id1 string
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: cfg(300, 200),
				Check: func(s *terraform.State) error {
					var err error
					id1, err = p3Attr(s, "docker_container.c", "id")
					return err
				},
			},
			{
				Config: cfg(500, 200),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("docker_container.c", plancheck.ResourceActionUpdate)}},
				Check: func(s *terraform.State) error {
					id, _ := p3Attr(s, "docker_container.c", "id")
					insp, err := ctrP3Inspect(t, s, "docker_container.c")
					if err != nil {
						return err
					}
					if id != id1 || insp.HostConfig.BlkioWeight != 500 {
						return fmt.Errorf("blkio_weight update: same container %v, BlkioWeight=%d", id == id1, insp.HostConfig.BlkioWeight)
					}
					return nil
				},
			},
			{
				Config: cfg(500, 400),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("docker_container.c", plancheck.ResourceActionReplace)}},
			},
		},
	})
}

// TestAccContainerVerify_dualStackPorts: a published port on a daemon that binds IPv4 and IPv6 plans empty. Skips
// (nothing proven) when the daemon publishes no "::" binding.
func TestAccContainerVerify_dualStackPorts(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-vds")
	sawV6 := false
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["httpd", "-f", "-p", "8080"]
  ports {
    container_port = 8080
  }
}
`, name),
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				for _, bs := range insp.NetworkSettings.Ports {
					for _, b := range bs {
						if b.HostIP.Is6() {
							sawV6 = true
						}
					}
				}
				t.Logf("published bindings: %+v", insp.NetworkSettings.Ports)
				return nil
			},
		}},
	})
	if !sawV6 {
		t.Skip("the daemon published no IPv6 binding: not a dual-stack host, so the dual-stack diff was not exercised")
	}
}

// TestAccContainerVerify_failedStartIsTracked: a create that gets as far as ContainerCreate and then fails (the
// command does not exist, so the start fails) leaves the container in state, tainted, so destroy removes it instead
// of orphaning it. This is the failure-path neighbour of an interrupted create; it does not deliver a signal.
func TestAccContainerVerify_failedStartIsTracked(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-vfail")
	c := testAccDockerClient(t)
	t.Cleanup(func() {
		_, _ = c.ContainerRemove(context.Background(), name, client.ContainerRemoveOptions{Force: true})
	})
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			if _, err := c.ContainerInspect(context.Background(), name, client.ContainerInspectOptions{}); !isNotFound(err) {
				return fmt.Errorf("container %s is still on the daemon after destroy (err=%v): it was not tracked in state", name, err)
			}
			return nil
		},
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["/definitely/not/a/binary"]
}
`, name),
			ExpectError: regexp.MustCompile(`(?is)(executable file not found|no such file|failed)`),
		}},
	})
}

// TestAccContainerVerify_desiredStates: state accepts running, created and exited; running <-> created switches in
// place; "paused" and "stopped" are not values.
func TestAccContainerVerify_desiredStates(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-vst")
	cfg := func(state string) string {
		return fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  state   = %q
}
`, name, state)
	}
	inPlace := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction("docker_container.c", plancheck.ResourceActionUpdate)}}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg("running"), Check: resource.TestCheckResourceAttr("docker_container.c", "running", "true")},
			{Config: cfg("paused"), PlanOnly: true, ExpectError: regexp.MustCompile(`(?is)(state|paused|must be one of|invalid)`)},
			{Config: cfg("stopped"), PlanOnly: true, ExpectError: regexp.MustCompile(`(?is)(state|stopped|must be one of|invalid)`)},
			{Config: cfg("created"), ConfigPlanChecks: inPlace, Check: func(s *terraform.State) error {
				// Documented: found running with state=created, the provider changes nothing.
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				if !insp.State.Running {
					return fmt.Errorf("state=created stopped the running container (%s); the guide says it changes nothing", insp.State.Status)
				}
				return resource.TestCheckResourceAttr("docker_container.c", "state", "created")(s)
			}},
			{Config: cfg("running"), ConfigPlanChecks: inPlace, Check: resource.TestCheckResourceAttr("docker_container.c", "running", "true")},
		},
	})
}

// verifyBlkioProbe skips the test when the daemon cannot start a container with a block IO weight (a kernel or cgroup
// setup without io.weight): that is the environment, not the provider.
func verifyBlkioProbe(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	c := testAccDockerClient(t)
	name := acctest.RandomWithPrefix("tfacc-vblkprobe")
	// The harness serves images from its own registry: take the rewritten reference.
	image := regexp.MustCompile(`"([^"]+)"`).FindStringSubmatch(hAccConfig(`image = "busybox:1.36"`))[1]
	actAccPull(t, c, image)
	res, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{Name: name, Config: &container.Config{Image: image, Cmd: []string{"true"}},
		HostConfig: &container.HostConfig{Resources: container.Resources{BlkioWeight: 300,
			BlkioWeightDevice: []*blkiodev.WeightDevice{{Path: "/dev/null", Weight: 200}}}}})
	if err != nil {
		t.Skipf("daemon rejects BlkioWeight: %v", err)
	}
	defer c.ContainerRemove(ctx, res.ID, client.ContainerRemoveOptions{Force: true})
	if _, err := c.ContainerStart(ctx, res.ID, client.ContainerStartOptions{}); err != nil {
		t.Skipf("daemon cannot start a container with a block IO weight or weight device (no io.weight / io.bfq.weight cgroup file: \"operation not supported\"): %v", err)
	}
}
