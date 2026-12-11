package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccServiceConvergeFailureLogs: a service whose task prints a marker
// line and never turns healthy fails to converge, and the error carries the
// task's log tail. Needs the -SwarmInit pass (name matches $SwarmAccRegex).
func TestAccServiceConvergeFailureLogs(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-svc-faillogs")
	marker := "tfacc-marker-" + acctest.RandString(8)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_service" "s" {
  name    = %[1]q
  image   = "busybox:1.36"
  command = ["sh", "-c", "echo %[2]s; sleep 3600"]
  healthcheck {
    test     = ["CMD", "false"]
    interval = "1s"
    timeout  = "1s"
    retries  = 1
  }
  converge_config {
    timeout = "40s"
    delay   = "2s"
  }
}
`, name, marker),
			ExpectError: regexp.MustCompile(regexp.QuoteMeta(marker)),
		}},
	})
}
