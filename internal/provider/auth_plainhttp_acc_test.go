package provider

// Verification lane "auth", row auth.plain-http-remote-registry-for-image-config: data.docker_registry_image against a
// plain-HTTP registry on a NON-loopback address (the harness's plainregistry, TF_ACC_PLAIN_HTTP_REGISTRY, published on
// a host address the manager daemon lists in insecure-registries and the provider process reaches directly).

import (
	"fmt"
	"os"
	"strings"
	"testing"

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
