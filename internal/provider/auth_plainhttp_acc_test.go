package provider

// Verification lane "auth", row auth.plain-http-remote-registry-for-image-config: data.docker_registry_image against a
// plain-HTTP registry on a NON-loopback address (the harness's plainregistry, TF_ACC_PLAIN_HTTP_REGISTRY, published on
// a host address the manager daemon lists in insecure-registries and the provider process reaches directly).

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccAuthRegistryImagePlainHTTPRemote pins the known issue registry-image-config-plain-http-remote. The daemon
// reads the manifest over its insecure-registries entry (the digest is filled); the provider's own registry
// client falls back to plain HTTP only for localhost and loopback addresses, so for this registry it speaks HTTPS to an
// HTTP port, cannot read the image config blob, and `config`, `labels` and `created` stay null (a warning says so,
// which this framework cannot read; the daemon returns no platforms for this single-manifest image). insecure_skip_verify does not help: it makes the provider read the registry
// itself, over HTTPS again, and that read fails. When the provider reads plain-HTTP registries on other hosts, this
// test must expect the config and the known issue goes away.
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
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Daemon path: the digest comes from the daemon, config / labels / created are null.
				Config: cfg(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "digest", want),
					func(s *terraform.State) error {
						attrs := s.RootModule().Resources[addr].Primary.Attributes
						for k, v := range attrs {
							if (k == "created" || k == "config" || strings.HasPrefix(k, "labels.") || strings.HasPrefix(k, "config.")) && v != "" {
								return fmt.Errorf("known issue registry-image-config-plain-http-remote no longer reproduces: %s = %q is set for a plain-HTTP registry on %s", k, v, reg)
							}
						}
						return nil
					},
				),
			},
			{
				// insecure_skip_verify turns TLS verification off but still speaks HTTPS: the direct read fails.
				Config:      cfg("  insecure_skip_verify = true\n"),
				ExpectError: regexp.MustCompile(`(?is)(http|tls|first record|oversized|certificate)`),
			},
		},
	})
}
