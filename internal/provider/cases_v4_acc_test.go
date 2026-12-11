package provider

// Acceptance tests for kreuzwerker v4 changelog cases (reference/verification/kreuzwerker-changelog-cases.csv).
// Swarm ones need the -SwarmInit pass.

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/client"
)

var casesV4EmptyPlan = resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
	PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}

// TestAccCasesV4_healthcheckChangeReplaces: kreuzwerker #989, changing healthcheck replaces the container.
func TestAccCasesV4_healthcheckChangeReplaces(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv4hc")
	cfg := func(interval string) string {
		return fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  healthcheck {
    test     = ["CMD", "true"]
    interval = %q
  }
}
`, name, interval)
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg("10s")},
			{Config: cfg("20s"), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("docker_container.c", plancheck.ResourceActionReplace)}},
				Check: func(s *terraform.State) error {
					insp, err := ctrP3Inspect(t, s, "docker_container.c")
					if err != nil {
						return err
					}
					if insp.Config.Healthcheck == nil || insp.Config.Healthcheck.Interval.Seconds() != 20 {
						return fmt.Errorf("healthcheck = %+v, want interval 20s", insp.Config.Healthcheck)
					}
					return nil
				}},
		},
	})
}

// TestAccCasesV4_stoppedContainerPorts: kreuzwerker #842, a container with ports that is not running plans empty.
func TestAccCasesV4_stoppedContainerPorts(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv4stp")
	cfg := fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["true"]
  state   = "exited"
  ports {
    container_port = 8080
    host_port      = 18942
  }
}
`, name)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config:           cfg,
			ConfigPlanChecks: casesV4EmptyPlan,
			Check:            resource.TestCheckResourceAttr("docker_container.c", "state", "exited"),
		}, {RefreshState: true}, {Config: cfg, PlanOnly: true}},
	})
}

// TestAccCasesV4_blkioThrottle: kreuzwerker #857, device read/write bps and iops reach the daemon and plan empty
// (blkio_weight_device is left to TestAccContainerVerify_blkio, which needs BFQ).
func TestAccCasesV4_blkioThrottle(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv4blk")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  blkio_device_read_bps   {
    path = "/dev/null"
    rate = 1048576
  }
  blkio_device_write_bps {
    path = "/dev/null"
    rate = 2097152
  }
  blkio_device_read_iops {
    path = "/dev/null"
    rate = 100
  }
  blkio_device_write_iops {
    path = "/dev/null"
    rate = 200
  }
}
`, name),
			ConfigPlanChecks: casesV4EmptyPlan,
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				r := insp.HostConfig.Resources
				if len(r.BlkioDeviceReadBps) != 1 || r.BlkioDeviceReadBps[0].Rate != 1048576 ||
					len(r.BlkioDeviceWriteBps) != 1 || r.BlkioDeviceWriteBps[0].Rate != 2097152 ||
					len(r.BlkioDeviceReadIOps) != 1 || r.BlkioDeviceReadIOps[0].Rate != 100 ||
					len(r.BlkioDeviceWriteIOps) != 1 || r.BlkioDeviceWriteIOps[0].Rate != 200 {
					return fmt.Errorf("throttle devices = %+v", r)
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV4_serviceInit: kreuzwerker #949, init = true lands in ContainerSpec.Init and plans empty.
func TestAccCasesV4_serviceInit(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-cv4init")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             svcP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_service" "s" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  init    = true
  placement {
    constraints = ["node.role==manager"]
  }
  converge_config {
    timeout = "2m"
  }
}
`, name),
			ConfigPlanChecks: casesV4EmptyPlan,
			Check: func(s *terraform.State) error {
				svc, err := svcP3Inspect(t, s, "docker_service.s")
				if err != nil {
					return err
				}
				cs := svc.Spec.TaskTemplate.ContainerSpec
				if cs == nil || cs.Init == nil || !*cs.Init {
					return fmt.Errorf("ContainerSpec.Init = %v, want true", cs)
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV4_maxFailureRatioZero: kreuzwerker #901, max_failure_ratio 0 and 0.0 are one value: no drift.
func TestAccCasesV4_maxFailureRatioZero(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-cv4mfr")
	cfg := func(v string) string {
		return fmt.Sprintf(`
resource "docker_service" "s" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  update_config {
    max_failure_ratio = %s
  }
  placement {
    constraints = ["node.role==manager"]
  }
  converge_config {
    timeout = "2m"
  }
}
`, name, v)
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             svcP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg("0"), ConfigPlanChecks: casesV4EmptyPlan},
			{Config: cfg("0.0"), PlanOnly: true},
		},
	})
}

// TestAccCasesV4_servicePlatformsNoDrift: kreuzwerker #892, a service with placement platforms keeps them across an
// update of another attribute and plans empty afterwards.
func TestAccCasesV4_servicePlatformsNoDrift(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-cv4plat")
	cfg := func(rev string) string {
		return fmt.Sprintf(`
resource "docker_service" "s" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  labels  = { rev = %q }
  placement {
    constraints = ["node.role==manager"]
    platforms {
      architecture = "amd64"
      os           = "linux"
    }
  }
  converge_config {
    timeout = "2m"
  }
}
`, name, rev)
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             svcP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg("a"), ConfigPlanChecks: casesV4EmptyPlan},
			{Config: cfg("b"), ConfigPlanChecks: casesV4EmptyPlan,
				Check: resource.TestCheckResourceAttr("docker_service.s", "placement.platforms.#", "1")},
		},
	})
}

// TestAccCasesV4_configLabels: kreuzwerker #854, docker_config labels land on the daemon object and update in place.
func TestAccCasesV4_configLabels(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-cv4cfg")
	cfg := func(v string) string {
		return fmt.Sprintf(`
resource "docker_config" "c" {
  name   = %q
  data   = base64encode("hello")
  labels = { team = %q }
}
`, name, v)
	}
	check := func(want string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			id, err := p3Attr(s, "docker_config.c", "id")
			if err != nil {
				return err
			}
			res, err := testAccDockerClient(t).ConfigInspect(t.Context(), id, client.ConfigInspectOptions{})
			if err != nil {
				return err
			}
			if got := res.Config.Spec.Labels["team"]; got != want {
				return fmt.Errorf("daemon label team = %q, want %q", got, want)
			}
			return nil
		}
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             svcP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg("a"), Check: check("a"), ConfigPlanChecks: casesV4EmptyPlan},
			{Config: cfg("b"), Check: check("b"), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("docker_config.c", plancheck.ResourceActionUpdate)}}},
		},
	})
}
