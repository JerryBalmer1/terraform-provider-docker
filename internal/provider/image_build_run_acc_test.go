package provider

import (
	"fmt"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccImageBuildRun builds an image from a Dockerfile through the classic Engine builder (POST /build, the
// default, no BuildKit), runs a container from it to completion and reads what it printed through
// docker_container_logs. It is in the PodmanMatrix smoke set: Podman has no BuildKit daemon API, so this is the
// build path that has to work there.
func TestAccImageBuildRun(t *testing.T) {
	testAccPreCheck(t)
	dir := t.TempDir()
	imgTestWrite(t, dir, map[string]string{
		"Dockerfile": hAccConfig("FROM alpine:3.20\nARG GREETING\nCOPY hello.txt /hello.txt\nRUN echo \"$GREETING\" > /greeting\n" +
			"CMD [\"sh\", \"-c\", \"echo built-$(cat /greeting)-$(cat /hello.txt)\"]\n"),
		"hello.txt": "v1",
	})
	name := acctest.RandomWithPrefix("tfacc-buildrun")
	cfg := fmt.Sprintf(`
resource "docker_image" "app" {
  name = "%[1]s:latest"
  build {
    context = %[2]q
    args    = { GREETING = "hi" }
  }
}
resource "docker_container" "run" {
  name         = %[1]q
  image        = docker_image.app.id
  state        = "exited"
  wait_timeout = "2m"
}
data "docker_container_logs" "run" {
  container = docker_container.run.id
}
`, name, filepath.ToSlash(dir))
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccImageCheckDestroy(t),
		Steps: []resource.TestStep{{
			Config: cfg,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestMatchResourceAttr("docker_image.app", "id", imgTestSHA),
				resource.TestCheckResourceAttr("docker_container.run", "exit_code", "0"),
				resource.TestMatchResourceAttr("data.docker_container_logs.run", "logs", regexp.MustCompile(`built-hi-v1`)),
			),
		}},
	})
}
