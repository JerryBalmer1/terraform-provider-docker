package provider

// Acceptance tests behind reference/verification/results/image.csv. Run on the dind harness manager.

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccImageVerify_digestOutputs: a pulled image exposes its sha256 digest (digest) and the repo@digest reference
// (image_digest_ref), and the daemon lists that digest in RepoDigests, so the value can pin a later pull.
func TestAccImageVerify_digestOutputs(t *testing.T) {
	testAccPreCheck(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_image" "b" {
  name         = %q
  keep_locally = true
}
`, actAccImage),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestMatchResourceAttr("docker_image.b", "digest", regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)),
				resource.TestMatchResourceAttr("docker_image.b", "image_digest_ref", regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)),
				func(s *terraform.State) error {
					digest, _ := p3Attr(s, "docker_image.b", "digest")
					ref, _ := p3Attr(s, "docker_image.b", "image_digest_ref")
					insp, err := testAccDockerClient(t).ImageInspect(context.Background(), actAccImage)
					if err != nil {
						return err
					}
					for _, rd := range insp.RepoDigests {
						if rd == ref && strings.HasSuffix(rd, "@"+digest) {
							return nil
						}
					}
					return fmt.Errorf("digest %s / ref %s not in RepoDigests %v", digest, ref, insp.RepoDigests)
				},
			),
		}},
	})
}

// TestAccImageVerify_importByName: docker_image imports by the name it carries on the daemon and by image ID; the
// imported state verifies against the applied one. By image ID the repository is unknown, so the digest of a repository
// that other tests also pushed this image to (manager:12380/busybox) may be picked: digest attributes are ignored there.
func TestAccImageVerify_importByName(t *testing.T) {
	testAccPreCheck(t)
	cfg := fmt.Sprintf(`
resource "docker_image" "b" {
  name         = %q
  keep_locally = true
}
`, actAccImage)
	ignore := []string{"keep_locally", "force_remove", "triggers", "adopt", "platform", "build", "inspect_json", "inspect", "engine_api_version", "docker_server_version"}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg},
			{Config: cfg, ResourceName: "docker_image.b", ImportState: true, ImportStateId: actAccImage, ImportStateVerify: true, ImportStateVerifyIgnore: ignore},
			{Config: cfg, ResourceName: "docker_image.b", ImportState: true, ImportStateIdFunc: func(s *terraform.State) (string, error) {
				return p3Attr(s, "docker_image.b", "id")
			}, ImportStateVerify: true, ImportStateVerifyIgnore: append([]string{"name", "image_ref", "digest", "image_digest_ref"}, ignore...)},
		},
	})
}

// TestAccImageVerify_twoTagsDestroyOne: two docker_tag resources on one image; dropping one untags only that name,
// the other tag and the source image stay, and destroying everything succeeds.
func TestAccImageVerify_twoTagsDestroyOne(t *testing.T) {
	testAccPreCheck(t)
	repo := "tfacc-vtag-" + strings.ToLower(acctest.RandString(6))
	cfg := func(second bool) string {
		s := fmt.Sprintf(`
resource "docker_image" "b" {
  name         = %q
  keep_locally = true
}
resource "docker_tag" "a" {
  source_image = docker_image.b.id
  target_image = "%s:a"
}
`, actAccImage, repo)
		if second {
			s += fmt.Sprintf(`
resource "docker_tag" "b" {
  source_image = docker_image.b.id
  target_image = "%s:b"
}
`, repo)
		}
		return s
	}
	has := func(ref string, want bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			_, err := testAccDockerClient(t).ImageInspect(context.Background(), ref)
			if want && err != nil {
				return fmt.Errorf("%s missing: %v", ref, err)
			}
			if !want && err == nil {
				return fmt.Errorf("%s still present", ref)
			}
			return nil
		}
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			return resource.ComposeTestCheckFunc(has(repo+":a", false), has(repo+":b", false), has(actAccImage, true))(nil)
		},
		Steps: []resource.TestStep{
			{Config: cfg(true), Check: resource.ComposeTestCheckFunc(has(repo+":a", true), has(repo+":b", true))},
			{Config: cfg(false), Check: resource.ComposeTestCheckFunc(has(repo+":a", true), has(repo+":b", false), has(actAccImage, true))},
		},
	})
}
