package provider

// Acceptance tests for kreuzwerker v2 Fix changelog cases (reference/verification/kreuzwerker-changelog-cases.csv).
// Swarm ones (the service delete) need the -SwarmInit pass; the rest run in the plain pass. The registry login one needs
// the harness authregistry (TF_ACC_AUTH_REGISTRY) and the context-modes one a POSIX host.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccCasesV2Fix_buildContextFileModes: kreuzwerker v2.18.0-398 (build files and context). A build context holding an
// executable (0755) and a private (0600) file builds, and the modes are the ones inside the image. (docker_registry_image
// has no build block here; the build is docker_image's.) Skips on Windows: a Windows file system has no such modes.
func TestAccCasesV2Fix_buildContextFileModes(t *testing.T) {
	testAccPreCheck(t)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes cannot be set on a Windows host")
	}
	dir := t.TempDir()
	imgTestWrite(t, dir, map[string]string{
		"Dockerfile": hAccConfig("FROM busybox:1.36\nCOPY ctx/ /app/\n"),
		"ctx/run.sh": "#!/bin/sh\necho hi\n",
		"ctx/secret": "s3cret\n",
	})
	if err := os.Chmod(filepath.Join(dir, "ctx", "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "ctx", "secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	sfx := strings.ToLower(acctest.RandString(6))
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_image" "i" {
  name = "tfacc-cv2f-modes-%[1]s:1"
  build {
    context = %[2]q
  }
}

resource "docker_container" "c" {
  name    = "tfacc-cv2f-modes-%[1]s"
  image   = docker_image.i.name
  command = ["stat", "-c", "MODE %%n %%a", "/app/run.sh", "/app/secret"]
  state   = "exited"
}
`, sfx, p3HCLPath(dir)),
			Check: resource.TestMatchResourceAttr("docker_container.c", "logs",
				regexp.MustCompile(`(?s)MODE /app/run\.sh 755.*MODE /app/secret 600`)),
		}},
	})
}

// TestAccCasesV2Fix_containerNoLogging: kreuzwerker v2.16.0-270 (log_driver default removed, computed). A container with
// no logging block applies, reports no logging block, and plans empty afterwards (the daemon's default driver is not
// written back).
func TestAccCasesV2Fix_containerNoLogging(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv2flog")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
}
`, name),
			ConfigPlanChecks: casesV4EmptyPlan,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("docker_container.c", "logging.driver"),
				func(s *terraform.State) error {
					insp, err := ctrP3Inspect(t, s, "docker_container.c")
					if err != nil {
						return err
					}
					if insp.HostConfig.LogConfig.Type == "" {
						return fmt.Errorf("daemon reports no log driver")
					}
					return nil
				}),
		}, {RefreshState: true}},
	})
}

// TestAccCasesV2Fix_uploadMtime: kreuzwerker v2.15.0-259 (current timestamp for file upload). A file uploaded with a files
// block has a modification time of about now (the tar header carries ModTime), not the epoch.
func TestAccCasesV2Fix_uploadMtime(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv2fmt")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sh", "-c", "echo AGE=$(( $(date +%%s) - $(stat -c %%Y /etc/cv2f.conf) ))"]
  state   = "exited"
  files {
    path    = "/etc/cv2f.conf"
    content = "hello"
  }
}
`, name),
			// An epoch mtime would print an age of about 1.7 billion seconds (10 digits).
			Check: resource.TestMatchResourceAttr("docker_container.c", "logs", regexp.MustCompile(`AGE=-?[0-9]{1,4}\b`)),
		}},
	})
}

// TestAccCasesV2Fix_serviceDeleteGracePeriod: kreuzwerker v2.13.0-227 (service delete deadline). A service with
// stop_grace_period = "0s" and one whose task ignores SIGTERM (so the stop waits out a short 3s grace period) both
// delete without a timeout error. Needs the -SwarmInit pass.
func TestAccCasesV2Fix_serviceDeleteGracePeriod(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	a := acctest.RandomWithPrefix("tfacc-cv2fsd0")
	b := acctest.RandomWithPrefix("tfacc-cv2fsd1")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             svcP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_service" "zero" {
  name              = %[1]q
  image             = "busybox:1.36"
  command           = ["sleep", "3600"]
  stop_grace_period = "0s"
  placement {
    constraints = ["node.role==manager"]
  }
  converge_config {
    timeout = "2m"
  }
}

resource "docker_service" "slow" {
  name              = %[2]q
  image             = "busybox:1.36"
  command           = ["sh", "-c", "trap '' TERM; while true; do sleep 1; done"]
  stop_grace_period = "3s"
  placement {
    constraints = ["node.role==manager"]
  }
  converge_config {
    timeout = "2m"
  }
}
`, a, b),
			ConfigPlanChecks: casesV4EmptyPlan,
		}},
	})
}

// TestAccCasesV2Fix_imageByID: kreuzwerker v2.12.0-151 (search local images with Docker image ID). A local image is found
// by its ID: the docker_image data source with name = <image id> resolves it, and docker_image imports by ID. Creating
// a docker_image resource with an ID as name is not supported (create pulls name), which this test does not exercise.
func TestAccCasesV2Fix_imageByID(t *testing.T) {
	testAccPreCheck(t)
	cfg := `
resource "docker_image" "base" {
  name         = "busybox:1.36"
  keep_locally = true
}

data "docker_image" "by_id" {
  name = docker_image.base.id
}
`
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestMatchResourceAttr("data.docker_image.by_id", "id", regexp.MustCompile(`^sha256:`)),
				resource.TestCheckResourceAttrPair("data.docker_image.by_id", "id", "docker_image.base", "id"))},
			{Config: cfg, ResourceName: "docker_image.base", ImportState: true,
				ImportStateCheck: func(is []*terraform.InstanceState) error {
					if len(is) != 1 || !strings.HasPrefix(is[0].ID, "sha256:") {
						return fmt.Errorf("imported by ID: %v", is)
					}
					return nil
				}},
		},
	})
}

// TestAccCasesV2Fix_userUnsetImageUser: kreuzwerker v2.9.0-318 (null user is a no-op). An image with a USER and a
// container with no user argument plan empty: the image's user is not reported as drift.
func TestAccCasesV2Fix_userUnsetImageUser(t *testing.T) {
	testAccPreCheck(t)
	dir := t.TempDir()
	imgTestWrite(t, dir, map[string]string{"Dockerfile": hAccConfig("FROM busybox:1.36\nUSER 1234:5678\n")})
	sfx := strings.ToLower(acctest.RandString(6))
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_image" "i" {
  name = "tfacc-cv2f-user-%[1]s:1"
  build {
    context = %[2]q
  }
}

resource "docker_container" "c" {
  name    = "tfacc-cv2f-user-%[1]s"
  image   = docker_image.i.name
  command = ["sleep", "3600"]
}
`, sfx, p3HCLPath(dir)),
			ConfigPlanChecks: casesV4EmptyPlan,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("docker_container.c", "user"),
				func(s *terraform.State) error {
					insp, err := ctrP3Inspect(t, s, "docker_container.c")
					if err != nil {
						return err
					}
					if insp.Config.User != "1234:5678" {
						return fmt.Errorf("the container did not inherit the image user: %q", insp.Config.User)
					}
					return nil
				}),
		}},
	})
}

// TestAccCasesV2Fix_registryAuthPull: kreuzwerker v2.8.0-143 (image pulling and local registry). docker_image pulls from a
// local (loopback, plain HTTP) registry that requires a login, with the credentials of the provider's registry_auth
// block. Uses the harness authregistry (TF_ACC_AUTH_REGISTRY); the credential helper half is TestRegistryAuthCredentialHelpers
// and TestAccAuthCredentialHelperPull.
func TestAccCasesV2Fix_registryAuthPull(t *testing.T) {
	addr := authVerifyRegistry(t)
	prov := fmt.Sprintf("provider \"docker\" {\n  registry_auth {\n    address  = %q\n    username = %q\n    password = %q\n  }\n}",
		addr, authVerifyUser, authVerifyPass)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			PreConfig: removeLocalForAuth(t, addr),
			Config:    authVerifyImageConfig(prov, addr, "1"),
			Check:     resource.TestCheckResourceAttrSet("docker_image.seed", "id"),
		}},
	})
}

// TestAccCasesV2Fix_removeAllPorts: kreuzwerker v2.8.0-168 (no-op when every ports block is deleted). Removing all ports
// blocks from a running container replaces it, the new container publishes nothing, and the plan is then empty.
func TestAccCasesV2Fix_removeAllPorts(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv2fprt")
	cfg := func(ports string) string {
		return fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
%s}
`, name, ports)
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg("  ports {\n    container_port = 8080\n    host_port      = 18946\n  }\n  ports {\n    container_port = 8081\n    host_port      = 18947\n  }\n"),
				ConfigPlanChecks: casesV4EmptyPlan},
			{Config: cfg(""), ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply:             []plancheck.PlanCheck{plancheck.ExpectResourceAction("docker_container.c", plancheck.ResourceActionReplace)},
				PostApplyPreRefresh:  []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: func(s *terraform.State) error {
					insp, err := ctrP3Inspect(t, s, "docker_container.c")
					if err != nil {
						return err
					}
					if len(insp.HostConfig.PortBindings) != 0 {
						return fmt.Errorf("port bindings after removing every ports block: %v", insp.HostConfig.PortBindings)
					}
					return nil
				}},
		},
	})
}

// TestAccCasesV2Fix_importNetworkVolumeLabels: kreuzwerker v2.8.0-label-for-network-and-volume-after-improt. Importing a
// network and a volume reads their labels back (and no owner label, as the provider sets no owner).
func TestAccCasesV2Fix_importNetworkVolumeLabels(t *testing.T) {
	testAccPreCheck(t)
	nname := acctest.RandomWithPrefix("tfacc-cv2fnet")
	vname := acctest.RandomWithPrefix("tfacc-cv2fvol")
	cfg := fmt.Sprintf(`
resource "docker_network" "n" {
  name   = %q
  labels = { team = "acc" }
}

resource "docker_volume" "v" {
  name   = %q
  labels = { team = "acc" }
}
`, nname, vname)
	check := func(is []*terraform.InstanceState) error {
		if len(is) != 1 {
			return fmt.Errorf("imported %d instances", len(is))
		}
		a := is[0].Attributes
		if a["labels.team"] != "acc" || a["labels.%"] != "1" {
			return fmt.Errorf("imported labels = %v", a)
		}
		return nil
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg},
			{Config: cfg, ResourceName: "docker_network.n", ImportState: true, ImportStateId: nname, ImportStateCheck: check},
			{Config: cfg, ResourceName: "docker_volume.v", ImportState: true, ImportStateId: vname, ImportStateCheck: check},
		},
	})
}

// TestAccCasesV2Fix_samePortTCPAndUDP: kreuzwerker v2.8.0-274 (same internal port, different protocol, recreated the
// container). Publishing 8053/tcp and 8053/udp applies once, both bindings reach the daemon, and the second plan is
// empty.
func TestAccCasesV2Fix_samePortTCPAndUDP(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv2fprot")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  ports {
    container_port = 8053
    host_port      = 18948
    protocol       = "tcp"
  }
  ports {
    container_port = 8053
    host_port      = 18949
    protocol       = "udp"
  }
}
`, name),
			ConfigPlanChecks: casesV4EmptyPlan,
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				var keys []string
				for k := range insp.HostConfig.PortBindings {
					keys = append(keys, fmt.Sprint(k))
				}
				if len(keys) != 2 {
					return fmt.Errorf("port bindings = %v, want 8053/tcp and 8053/udp", keys)
				}
				return nil
			},
		}, {RefreshState: true}},
	})
}
