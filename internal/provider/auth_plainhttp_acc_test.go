package provider

// Verification lane "auth", row auth.plain-http-remote-registry-for-image-config: data.docker_registry_image against a
// plain-HTTP registry on a NON-loopback address (the harness's plainregistry, TF_ACC_PLAIN_HTTP_REGISTRY, published on
// a host address the manager daemon lists in insecure-registries and the provider process reaches directly).

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccAuthRegistryImagePlainHTTPRemote reads an image from a plain-HTTP registry on a non-loopback address that the
// daemon lists in insecure-registries. The provider reads the config blob over plain HTTP too (the daemon declares the
// registry insecure), so `config` is filled, with and without insecure_skip_verify; `labels` and `created` stay null only
// because the seeded image config carries neither. (It used to pin known issue registry-image-config-plain-http-remote:
// config null, and insecure_skip_verify failing with an HTTPS-to-HTTP error.)
func TestAccAuthRegistryImagePlainHTTPRemote(t *testing.T) {
	testAccPreCheck(t)
	reg := os.Getenv("TF_ACC_PLAIN_HTTP_REGISTRY")
	if reg == "" {
		t.Skip("TF_ACC_PLAIN_HTTP_REGISTRY not set (test/harness plainregistry on a non-loopback address); skipping")
	}
	if strings.HasPrefix(reg, "127.") || strings.HasPrefix(reg, "localhost") {
		t.Skipf("TF_ACC_PLAIN_HTTP_REGISTRY=%s is a loopback address; the issue only exists for other hosts", reg)
	}
	want := rSeedRegistry(t, "http", reg, "tfacc/plainhttp", "v1")
	cfg := func(extra string) string {
		return fmt.Sprintf(`
data "docker_registry_image" "plain" {
  name = "%s/tfacc/plainhttp:v1"
%s}
`, reg, extra)
	}
	const addr = "data.docker_registry_image.plain"
	check := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(addr, "digest", want),
		func(s *terraform.State) error {
			attrs := s.RootModule().Resources[addr].Primary.Attributes
			for k, v := range attrs {
				if strings.HasPrefix(k, "config.") && v != "" {
					return nil
				}
			}
			return fmt.Errorf("config is null for the plain-HTTP registry %s; attributes: %v", reg, attrs)
		},
	)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Daemon path: digest from the daemon, image config read from the registry over plain HTTP.
				Config: cfg(""),
				Check:  check,
			},
			{
				// Direct path: insecure_skip_verify only turns certificate checks off; the registry is still
				// plain HTTP because the daemon declares it insecure.
				Config: cfg("  insecure_skip_verify = true\n"),
				Check:  check,
			},
		},
	})
}

// TestAccAuthRegistryImagePlainHTTPDelete destroys a docker_registry_image (keep_remotely = false) that lives on the
// harness plain-HTTP registry at a non-loopback address. The provider's manifest DELETE tries HTTPS, fails, and falls
// back to plain HTTP because the daemon lists that registry in insecure-registries (GET /info); the manifest must be
// gone (404) afterwards. Before this, the DELETE fell back for loopback registries only and left the manifest behind
// with a warning.
func TestAccAuthRegistryImagePlainHTTPDelete(t *testing.T) {
	testAccPreCheck(t)
	reg := os.Getenv("TF_ACC_PLAIN_HTTP_REGISTRY")
	if reg == "" {
		t.Skip("TF_ACC_PLAIN_HTTP_REGISTRY not set (test/harness plainregistry on a non-loopback address); skipping")
	}
	if strings.HasPrefix(reg, "127.") || strings.HasPrefix(reg, "localhost") {
		t.Skipf("TF_ACC_PLAIN_HTTP_REGISTRY=%s is a loopback address; the fallback under test is for other hosts", reg)
	}
	dir := t.TempDir()
	imgTestWrite(t, dir, map[string]string{"Dockerfile": hAccConfig("FROM alpine:3.20\nRUN echo plain-delete > /pd\n")})
	repo := "tfacc/plaindel-" + strings.ToLower(acctest.RandString(6))
	cfg := fmt.Sprintf(`
resource "docker_image" "img" {
  name = "%[1]s/%[2]s:1"
  build {
    context = %[3]q
  }
}

resource "docker_registry_image" "img" {
  name          = docker_image.img.name
  keep_remotely = false
}
`, reg, repo, p3HCLPath(dir))
	var digest string
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			code, _, err := regP3Manifest(reg, repo, digest)
			if err != nil {
				return err
			}
			if code != http.StatusNotFound {
				return fmt.Errorf("manifest %s@%s still served by %s (HTTP %d) after destroy", repo, digest, reg, code)
			}
			return nil
		},
		Steps: []resource.TestStep{{
			Config: cfg,
			Check: func(s *terraform.State) error {
				digest, _ = p3Attr(s, "docker_registry_image.img", "digest")
				code, served, err := regP3Manifest(reg, repo, "1")
				if err != nil {
					return err
				}
				if code != http.StatusOK || served != digest || digest == "" {
					return fmt.Errorf("registry %s answers %d with digest %q, state has %q", reg, code, served, digest)
				}
				return nil
			},
		}},
	})
}
