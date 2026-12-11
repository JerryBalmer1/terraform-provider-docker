package provider

// Acceptance tests for kreuzwerker v2 Feat changelog cases (reference/verification/kreuzwerker-changelog-cases.csv).
// Swarm ones need the -SwarmInit pass.

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/client"
)

// TestAccCasesV2Feat_privileged covers v2.8.0-add-privileged-option-to-docker-containe and
// v2.8.0-add-privileged-option-to-docker-containe-2: privileged = true shows as HostConfig.Privileged on the daemon.
// security_opt is set explicitly because the daemon adds label=disable to a privileged container; the unset case is
// pinned by TestAccCasesV2Feat_privilegedGap.
func TestAccCasesV2Feat_privileged(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv2epriv")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name         = %q
  image        = "busybox:1.36"
  command      = ["sleep", "3600"]
  privileged   = true
  security_opt = ["label=disable"]
}
`, name),
			ConfigPlanChecks: casesV4EmptyPlan,
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				if !insp.HostConfig.Privileged {
					return fmt.Errorf("HostConfig.Privileged = false, want true")
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV2Feat_privilegedGap covers v2.8.0-add-privileged-option-to-docker-containe(-2), GAP: privileged = true
// without security_opt fails to apply, because the daemon adds security_opt = ["label=disable"] that the plan left
// null ("Provider produced inconsistent result ... .security_opt: was null"). Pins the current behaviour; when
// security_opt is computed under privileged, turn this into a success test and answer both rows yes.
func TestAccCasesV2Feat_privilegedGap(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv2eprivg")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name       = %q
  image      = "busybox:1.36"
  command    = ["sleep", "3600"]
  privileged = true
}
`, name),
			ExpectError: regexp.MustCompile(`(?s)inconsistent result after apply.*security_opt: was null`),
		}},
	})
}

// TestAccCasesV2Feat_workingDir covers v2.8.0-181: working_dir = "/tmp" is Config.WorkingDir on the daemon.
func TestAccCasesV2Feat_workingDir(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-cv2ewd")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_container" "c" {
  name        = %q
  image       = "busybox:1.36"
  command     = ["sleep", "3600"]
  working_dir = "/tmp"
}
`, name),
			ConfigPlanChecks: casesV4EmptyPlan,
			Check: func(s *terraform.State) error {
				insp, err := ctrP3Inspect(t, s, "docker_container.c")
				if err != nil {
					return err
				}
				if insp.Config.WorkingDir != "/tmp" {
					return fmt.Errorf("Config.WorkingDir = %q, want /tmp", insp.Config.WorkingDir)
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV2Feat_imageID covers v2.21.0-450: docker_image.id (kreuzwerker's image_id) equals the daemon's
// image ID after a pull.
func TestAccCasesV2Feat_imageID(t *testing.T) {
	testAccPreCheck(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccImageCheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: `
resource "docker_image" "a" {
  name = "alpine:3.20"
}
`,
			Check: func(s *terraform.State) error {
				id, err := p3Attr(s, "docker_image.a", "id")
				if err != nil {
					return err
				}
				insp, err := testAccDockerClient(t).ImageInspect(t.Context(), id)
				if err != nil {
					return err
				}
				if insp.ID != id {
					return fmt.Errorf("docker_image.id = %q, daemon image ID = %q", id, insp.ID)
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV2Feat_imageTriggers covers v2.20.1-425: changing a triggers value replaces docker_image.
func TestAccCasesV2Feat_imageTriggers(t *testing.T) {
	testAccPreCheck(t)
	cfg := func(v string) string {
		return fmt.Sprintf(`
resource "docker_image" "a" {
  name     = "alpine:3.20"
  triggers = { rev = %q }
}
`, v)
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccImageCheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg("1"), ConfigPlanChecks: casesV4EmptyPlan},
			{Config: cfg("1"), PlanOnly: true},
			{Config: cfg("2"), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("docker_image.a", plancheck.ResourceActionReplace)}},
				Check: resource.TestCheckResourceAttr("docker_image.a", "triggers.rev", "2")},
		},
	})
}

// TestAccCasesV2Feat_serviceMaxReplicas covers v2.11.0-112: placement.max_replicas reaches
// Spec.TaskTemplate.Placement.MaxReplicas. Needs the -SwarmInit pass.
func TestAccCasesV2Feat_serviceMaxReplicas(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-cv2emr")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             svcP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_service" "s" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  placement {
    constraints  = ["node.role==manager"]
    max_replicas = 1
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
				pl := svc.Spec.TaskTemplate.Placement
				if pl == nil || pl.MaxReplicas != 1 {
					return fmt.Errorf("Placement = %+v, want MaxReplicas 1", pl)
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV2Feat_networkAttachable covers v2.8.0-92: an attachable overlay network is Attachable on the
// daemon. Needs the -SwarmInit pass.
func TestAccCasesV2Feat_networkAttachable(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-cv2eatt")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_network" "n" {
  name       = %q
  driver     = "overlay"
  attachable = true
}
`, name),
			ConfigPlanChecks: casesV4EmptyPlan,
			Check: func(s *terraform.State) error {
				id, err := p3Attr(s, "docker_network.n", "id")
				if err != nil {
					return err
				}
				res, err := testAccDockerClient(t).NetworkInspect(t.Context(), id, client.NetworkInspectOptions{})
				if err != nil {
					return err
				}
				if !res.Network.Attachable {
					return fmt.Errorf("Network.Attachable = false, want true")
				}
				return nil
			},
		}},
	})
}

// TestAccCasesV2Feat_serviceFileOwnership covers v2.8.0-231: uid, gid and mode on service secrets and configs
// reach ContainerSpec.Secrets[].File / Configs[].File. Needs the -SwarmInit pass.
func TestAccCasesV2Feat_serviceFileOwnership(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	sfx := acctest.RandString(6)
	secName, cfgName, svcName := "tfacc-cv2esec-"+sfx, "tfacc-cv2ecfg-"+sfx, "tfacc-cv2efo-"+sfx
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             svcP3CheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_secret" "s" {
  name = %q
  data = base64encode("s3cr3t")
}

resource "docker_config" "c" {
  name = %q
  data = base64encode("cfg")
}

resource "docker_service" "s" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  secrets {
    secret_id = docker_secret.s.id
    file_name = "/run/secrets/own"
    uid       = "1000"
    gid       = "1000"
    mode      = 292
  }
  configs {
    config_id = docker_config.c.id
    file_name = "/own.cfg"
    uid       = "1000"
    gid       = "1000"
    mode      = 292
  }
  placement {
    constraints = ["node.role==manager"]
  }
  converge_config {
    timeout = "2m"
  }
}
`, secName, cfgName, svcName),
			ConfigPlanChecks: casesV4EmptyPlan,
			Check: func(s *terraform.State) error {
				svc, err := svcP3Inspect(t, s, "docker_service.s")
				if err != nil {
					return err
				}
				cs := svc.Spec.TaskTemplate.ContainerSpec
				if cs == nil || len(cs.Secrets) != 1 || cs.Secrets[0].File == nil || len(cs.Configs) != 1 || cs.Configs[0].File == nil {
					return fmt.Errorf("ContainerSpec = %+v, want one secret and one config with File", cs)
				}
				for _, f := range []struct {
					what, uid, gid string
					mode           uint32
				}{
					{"secret", cs.Secrets[0].File.UID, cs.Secrets[0].File.GID, uint32(cs.Secrets[0].File.Mode)},
					{"config", cs.Configs[0].File.UID, cs.Configs[0].File.GID, uint32(cs.Configs[0].File.Mode)},
				} {
					if f.uid != "1000" || f.gid != "1000" || f.mode != 292 {
						return fmt.Errorf("%s file uid/gid/mode = %s/%s/%d, want 1000/1000/292", f.what, f.uid, f.gid, f.mode)
					}
				}
				return nil
			},
		}},
	})
}
