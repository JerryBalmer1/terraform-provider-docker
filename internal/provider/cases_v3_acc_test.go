package provider

// Acceptance tests for kreuzwerker v3 changelog cases (reference/verification/kreuzwerker-changelog-cases.csv).
// Swarm ones need the -SwarmInit pass.

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

var casesV3EmptyPlan = resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
	PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}

// TestAccCasesV3_serviceLabelsUpdateInPlace: kreuzwerker v3.9.0 #814 (id v3.9.0-814), changing only the labels of a
// docker_service plans an update (not a replace) and keeps the service ID. Needs the -SwarmInit pass.
func TestAccCasesV3_serviceLabelsUpdateInPlace(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-cv3lbl")
	cfg := func(v string) string {
		return fmt.Sprintf(`
resource "docker_service" "s" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  labels  = { team = %q }
  placement {
    constraints = ["node.role==manager"]
  }
  converge_config {
    timeout = "2m"
  }
}
`, name, v)
	}
	var first string
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             svcP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg("a"), Check: func(s *terraform.State) (err error) {
				first, err = p3Attr(s, "docker_service.s", "id")
				return err
			}},
			{Config: cfg("b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("docker_service.s", plancheck.ResourceActionUpdate)}},
				Check: func(s *terraform.State) error {
					svc, err := svcP3Inspect(t, s, "docker_service.s")
					if err != nil {
						return err
					}
					if svc.ID != first {
						return fmt.Errorf("service ID changed from %s to %s", first, svc.ID)
					}
					if got := svc.Spec.Labels["team"]; got != "b" {
						return fmt.Errorf("daemon label team = %q, want b", got)
					}
					return nil
				}},
		},
	})
}

// TestAccCasesV3_imageBuildAdditionalContexts: kreuzwerker v3.8.0 #798 (id v3.8.0-798), build.additional_contexts
// names an extra directory context that the Dockerfile reads with COPY --from=extra (BuildKit). The RUN grep fails the
// build when the file is absent or has other content.
func TestAccCasesV3_imageBuildAdditionalContexts(t *testing.T) {
	testAccPreCheck(t)
	dir, extra := t.TempDir(), t.TempDir()
	imgTestWrite(t, dir, map[string]string{
		"Dockerfile": hAccConfig("FROM busybox:1.36\nCOPY --from=extra marker.txt /marker.txt\nRUN grep -q cv3-extra-context /marker.txt\n"),
	})
	imgTestWrite(t, extra, map[string]string{"marker.txt": "cv3-extra-context\n"})
	name := "tfacc-cv3ctx-" + acctest.RandString(6) + ":latest"
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccImageCheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_image" "a" {
  name = %q
  build {
    context             = %q
    builder             = "buildkit"
    additional_contexts = { extra = %q }
  }
}
`, name, filepath.ToSlash(dir), filepath.ToSlash(extra)),
			ConfigPlanChecks: casesV3EmptyPlan,
			Check:            resource.TestMatchResourceAttr("docker_image.a", "id", regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)),
		}},
	})
}

// TestAccCasesV3_imageBuildArgs: kreuzwerker v3.1.0 #681 (id v3.1.0-681), build.args reach the daemon on the classic and
// on the BuildKit builder. The Dockerfile fails the build unless ARG V equals the value, and bakes it into a label.
func TestAccCasesV3_imageBuildArgs(t *testing.T) {
	testAccPreCheck(t)
	dir := t.TempDir()
	imgTestWrite(t, dir, map[string]string{
		"Dockerfile": hAccConfig("FROM busybox:1.36\nARG V\nRUN test \"$V\" = cv3-arg-value\nLABEL cv3.arg=$V\n"),
	})
	sfx := acctest.RandString(6)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccImageCheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_image" "classic" {
  name = "tfacc-cv3arg-classic-%[1]s:latest"
  build {
    context = %[2]q
    builder = "classic"
    args    = { V = "cv3-arg-value" }
  }
}
resource "docker_image" "buildkit" {
  name = "tfacc-cv3arg-bk-%[1]s:latest"
  build {
    context = %[2]q
    builder = "buildkit"
    args    = { V = "cv3-arg-value" }
  }
}
`, sfx, filepath.ToSlash(dir)),
			ConfigPlanChecks: casesV3EmptyPlan,
			Check: func(s *terraform.State) error {
				for _, addr := range []string{"docker_image.classic", "docker_image.buildkit"} {
					id, err := p3Attr(s, addr, "id")
					if err != nil {
						return err
					}
					res, err := testAccDockerClient(t).ImageInspect(context.Background(), id)
					if err != nil {
						return err
					}
					if got := res.Config.Labels["cv3.arg"]; got != "cv3-arg-value" {
						return fmt.Errorf("%s label cv3.arg = %q, want cv3-arg-value", addr, got)
					}
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV3_buildxBuilderRecreatedOutOfBand: kreuzwerker v3.8.0 #797 (id v3.8.0-797), when the builder container
// is removed out of band, the next plan creates the docker_buildx_builder again (Read drops it from state). Uses the
// docker-container driver, like TestAccBuildxBuilder_basic.
func TestAccCasesV3_buildxBuilderRecreatedOutOfBand(t *testing.T) {
	testAccPreCheck(t)
	const bname = "tfacccv3"
	ctr, vol := "buildx_buildkit_"+bname+"0", "buildx_buildkit_"+bname+"0_state"
	cfg := `
resource "docker_buildx_builder" "b" {
  name = "` + bname + `"
}`
	c := testAccDockerClient(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if _, err := c.ContainerInspect(context.Background(), ctr, client.ContainerInspectOptions{}); !isNotFound(err) {
				return fmt.Errorf("builder container still exists (%v)", err)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() {
					ctx := context.Background()
					if _, err := c.ContainerRemove(ctx, ctr, client.ContainerRemoveOptions{Force: true}); err != nil {
						t.Fatal(err)
					}
					_, _ = c.VolumeRemove(ctx, vol, client.VolumeRemoveOptions{Force: true})
				},
				Config: cfg, PlanOnly: true, ExpectNonEmptyPlan: true,
			},
			{Config: cfg, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("docker_buildx_builder.b", plancheck.ResourceActionCreate)}}},
		},
	})
}

// TestAccCasesV3_volumeRecreatedOutOfBand: kreuzwerker v3.6.2 #749 (id v3.6.2-749), when the volume is removed out of
// band, the next plan creates the docker_volume again (Read drops it from state).
func TestAccCasesV3_volumeRecreatedOutOfBand(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv3vol")
	cfg := fmt.Sprintf(`
resource "docker_volume" "v" {
  name = %q
}
`, name)
	c := testAccDockerClient(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if _, err := c.VolumeInspect(context.Background(), name, client.VolumeInspectOptions{}); !isNotFound(err) {
				return fmt.Errorf("volume still exists (%v)", err)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() {
					if _, err := c.VolumeRemove(context.Background(), name, client.VolumeRemoveOptions{Force: true}); err != nil {
						t.Fatal(err)
					}
				},
				Config: cfg, PlanOnly: true, ExpectNonEmptyPlan: true,
			},
			{Config: cfg, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("docker_volume.v", plancheck.ResourceActionCreate)}}},
		},
	})
}

// TestAccCasesV3_containerNetworkMode: kreuzwerker v3.7.0 #773 (id v3.7.0-773), network_mode = "bridge" reaches
// HostConfig.NetworkMode and plans empty. The host and container:<name> modes are covered by
// TestAccCasesV3_containerNetworkModeHost (memory_reservation is covered by TestContainerUpdateMemoryCapability).
func TestAccCasesV3_containerNetworkMode(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv3nm")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "bridge" {
  name         = %q
  image        = "busybox:1.36"
  command      = ["sleep", "3600"]
  network_mode = "bridge"
}
`, name),
			ConfigPlanChecks: casesV3EmptyPlan,
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.bridge")
				if err != nil {
					return err
				}
				if got := string(insp.HostConfig.NetworkMode); got != "bridge" {
					return fmt.Errorf("HostConfig.NetworkMode = %q, want bridge", got)
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV3_containerNetworkModeHost: kreuzwerker v3.7.0 #773 (id v3.7.0-773), network_mode = "host" and
// "container:<name>" apply (the hostname the daemon reports is not reported when hostname is unset), reach
// HostConfig.NetworkMode and plan empty.
func TestAccCasesV3_containerNetworkModeHost(t *testing.T) {
	testAccPreCheck(t)
	base := acctest.RandomWithPrefix("tfacc-cv3nmh")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "host" {
  name         = "%[1]s-host"
  image        = "busybox:1.36"
  command      = ["sleep", "3600"]
  network_mode = "host"
}
resource "docker_container" "joined" {
  name         = "%[1]s-joined"
  image        = "busybox:1.36"
  command      = ["sleep", "3600"]
  network_mode = "container:${docker_container.host.name}"
}
`, base),
			ConfigPlanChecks: casesV3EmptyPlan,
			Check: func(s *terraform.State) error {
				h, err := ctrP3Inspect(t, s, "docker_container.host")
				if err != nil {
					return err
				}
				if got := string(h.HostConfig.NetworkMode); got != "host" {
					return fmt.Errorf("host: HostConfig.NetworkMode = %q, want host", got)
				}
				j, err := ctrP3Inspect(t, s, "docker_container.joined")
				if err != nil {
					return err
				}
				if got := string(j.HostConfig.NetworkMode); got != "container:"+h.ID {
					return fmt.Errorf("joined: HostConfig.NetworkMode = %q, want container:%s", got, h.ID)
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV3_containerCgroupParent: kreuzwerker v3.6.2 #746 (id v3.6.2-746) and v3.6.1 #609 (id v3.6.1-609),
// cgroup_parent reaches HostConfig.CgroupParent and the plan stays empty.
func TestAccCasesV3_containerCgroupParent(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv3cg")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name          = %q
  image         = "busybox:1.36"
  command       = ["sleep", "3600"]
  cgroup_parent = "tfacc-cv3-parent"
}
`, name),
			ConfigPlanChecks: casesV3EmptyPlan,
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				if got := insp.HostConfig.CgroupParent; got != "tfacc-cv3-parent" {
					return fmt.Errorf("HostConfig.CgroupParent = %q, want tfacc-cv3-parent", got)
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV3_containerWaitHealthy: kreuzwerker v3.4.0 #709 (id v3.4.0-709) and v3.0.1 #506 (id v3.0.1-506), wait =
// true on a container with a healthcheck returns only once the daemon reports it healthy.
func TestAccCasesV3_containerWaitHealthy(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv3wh")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name         = %q
  image        = "busybox:1.36"
  command      = ["sleep", "3600"]
  wait         = true
  wait_timeout = "2m"
  healthcheck {
    test     = ["CMD", "true"]
    interval = "1s"
    retries  = 2
  }
}
`, name),
			ConfigPlanChecks: casesV3EmptyPlan,
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				if insp.State == nil || insp.State.Health == nil || insp.State.Health.Status != container.Healthy {
					return fmt.Errorf("State.Health = %+v, want healthy right after apply", insp.State)
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV3_containerWaitExitFails: kreuzwerker v3.4.0 #709 (id v3.4.0-709), wait = true on a container whose
// command exits fails the apply instead of waiting for the timeout.
func TestAccCasesV3_containerWaitExitFails(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv3we")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name         = %q
  image        = "busybox:1.36"
  command      = ["sh", "-c", "exit 3"]
  wait         = true
  wait_timeout = "1m"
}
`, name),
			ExpectError: regexp.MustCompile(`(?s)did not become ready.*exited \(code 3\)`),
		}},
	})
}

// TestAccCasesV3_containerFixedImageID: kreuzwerker v3.4.0 #711 (id v3.4.0-711), image set to a sha256:<id> reference
// applies and plans empty (the configured value is kept, not replaced by the name the daemon reports).
func TestAccCasesV3_containerFixedImageID(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv3img")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_image" "b" {
  name         = "busybox:1.36"
  keep_locally = true
}
resource "docker_container" "c" {
  name    = %q
  image   = docker_image.b.id
  command = ["sleep", "3600"]
}
`, name),
			ConfigPlanChecks: casesV3EmptyPlan,
			Check:            resource.TestMatchResourceAttr("docker_container.c", "image", regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)),
		}, {RefreshState: true}},
	})
}
