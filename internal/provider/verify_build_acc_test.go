package provider

// Verification lane "build" (reference/verification/results/build.csv). Each test proves one capability-matrix row on
// the real harness daemon; the rows that prove an absence assert today's behaviour and say what to update when it changes.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccBuildVerify_kubernetesDriverAbsent: driver = "kubernetes" is rejected at plan time. When the kubernetes driver
// is implemented (partial_marker buildx:builder), this test must become a real apply and the row go to pass.
func TestAccBuildVerify_kubernetesDriverAbsent(t *testing.T) {
	testAccPreCheck(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
resource "docker_buildx_builder" "k" {
  name     = "tfacc-k8s"
  driver   = "kubernetes"
}`,
			ExpectError: regexp.MustCompile(`(?s)driver.*(docker-container|kubernetes)`),
		}},
	})
}

// TestAccBuildVerify_bakePolicyNotEvaluated: a deny-everything Rego policy on a bake target does not stop the build,
// because policies are parsed and reported, never evaluated (partial_marker buildx:bake). The day Rego is evaluated this
// build fails: change the test to expect the denial and move the row to pass. The plan-time warning that says so is
// asserted on the same definition through ValidateConfig (the acceptance framework cannot read plan warnings).
func TestAccBuildVerify_bakePolicyNotEvaluated(t *testing.T) {
	testAccPreCheck(t)
	dir := t.TempDir()
	rego := filepath.ToSlash(filepath.Join(dir, "deny.rego"))
	if err := os.WriteFile(rego, []byte("package docker\n\ndefault allow := false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.ToSlash(filepath.Join(dir, "result.json"))
	bake := fmt.Sprintf(`target "default" {
  dockerfile-inline = "FROM %s\nRUN echo policy > /p"
  tags              = ["tfacc-bake-policy:latest"]
  policy            = [{ filename = %q }]
}
`, actAccImage, rego)
	// At plan time the action warns, naming the target.
	resp := bakeValidate(t, map[string]tftypes.Value{"content": actTfStr(bake)})
	if ws := resp.Diagnostics.Warnings(); resp.Diagnostics.HasError() || len(ws) != 1 ||
		!strings.Contains(ws[0].Detail(), `"default"`) || !strings.Contains(ws[0].Detail(), "not evaluated") {
		t.Fatalf("plan-time policy warning: %v", resp.Diagnostics)
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   actAccVersionChecks,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "terraform_data" "t" {
  input = "1"
  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.docker_buildx_bake.b]
    }
  }
}

action "docker_buildx_bake" "b" {
  config {
    content = <<-EOT
%s    EOT
    load        = true
    result_path = %q
  }
}
`, bake, out),
			Check: func(*terraform.State) error {
				b, err := os.ReadFile(out)
				if err != nil {
					return fmt.Errorf("a deny-all policy no longer lets the bake finish (policy now evaluated?): %w", err)
				}
				if !strings.Contains(string(b), "tfacc-bake-policy:latest") {
					return fmt.Errorf("result: %s", b)
				}
				return nil
			},
		}},
	})
}

// TestAccBuildVerify_dockerfileLabsFlagsRejected: data.docker_dockerfile fails on `ENV --unset` (labs syntax). When the
// parser handles labs-only flags (upstream_surface buildkit:flag/ENV --unset), expect success and move the row to pass.
func TestAccBuildVerify_dockerfileLabsFlagsRejected(t *testing.T) {
	testAccPreCheck(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
data "docker_dockerfile" "labs" {
  content = "# syntax=docker/dockerfile:1-labs\nFROM busybox:1.36\nENV A=1\nENV --unset A\n"
}`,
			ExpectError: regexp.MustCompile(`(?i)ENV must have two arguments`),
		}},
	})
}

// TestAccBuildVerify_sbomProvenanceAttestations builds with sbom and provenance on the containerd-store node and reads
// both predicate types back from the daemon.
func TestAccBuildVerify_sbomProvenanceAttestations(t *testing.T) {
	testAccPreCheck(t)
	p6aRequireContainerdNode(t)
	dir := t.TempDir()
	imgTestWrite(t, dir, map[string]string{
		"Dockerfile": hAccConfig("# syntax=docker/dockerfile:1\nFROM " + actAccImage + "\nRUN echo att > /att\n"),
	})
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "docker_image" "a" {
  name = "tfacc-verify-attest:latest"
  build {
    context    = %q
    builder    = "buildkit"
    sbom       = true
    provenance = "max"
  }
}
data "docker_image_attestations" "sbom" {
  name            = docker_image.a.name
  predicate_types = ["https://spdx.dev/Document"]
}
data "docker_image_attestations" "prov" {
  name            = docker_image.a.name
  predicate_types = ["https://slsa.dev/provenance/v1"]
}
`, filepath.ToSlash(dir)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestMatchResourceAttr("data.docker_image_attestations.sbom", "attestations.#", regexp.MustCompile(`^[1-9]`)),
				resource.TestMatchResourceAttr("data.docker_image_attestations.prov", "attestations.#", regexp.MustCompile(`^[1-9]`)),
			),
		}},
	})
}

// TestAccBuildVerify_remoteBuildkitTLS: the `remote` driver against the harness's buildkit service (buildkitd over TCP with
// mutual TLS, TF_ACC_BUILDKIT_TLS_ADDR; the harness server certificate has SAN localhost). With the harness CA and client
// certificate the builder lists BuildKit's workers and reports its version; without the client certificate, or with a
// server name the certificate does not carry, creating it fails at the TLS handshake.
func TestAccBuildVerify_remoteBuildkitTLS(t *testing.T) {
	testAccPreCheck(t)
	addr, ca, cert, key := os.Getenv("TF_ACC_BUILDKIT_TLS_ADDR"), os.Getenv("TF_ACC_TLS_CA"), os.Getenv("TF_ACC_TLS_CERT"), os.Getenv("TF_ACC_TLS_KEY")
	if addr == "" || ca == "" || cert == "" || key == "" {
		t.Skip("TF_ACC_BUILDKIT_TLS_ADDR / TF_ACC_TLS_* not set (test/harness buildkit service); skipping")
	}
	cfg := func(name, remote string) string {
		return fmt.Sprintf(`
resource "docker_buildx_builder" "r" {
  name     = %q
  driver   = "remote"
  endpoint = %q
  remote {
%s
  }
}
`, name, addr, remote)
	}
	good := fmt.Sprintf("    cacert     = %q\n    cert       = %q\n    key        = %q\n    servername = \"localhost\"", ca, cert, key)
	noClientCert := fmt.Sprintf("    cacert     = %q\n    servername = \"localhost\"", ca)
	wrongName := fmt.Sprintf("    cacert     = %q\n    cert       = %q\n    key        = %q\n    servername = \"buildkit.invalid\"", ca, cert, key)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("tfacc-remote-nocert", noClientCert), ExpectError: regexp.MustCompile(`(?is)Cannot reach the remote BuildKit`)},
			{Config: cfg("tfacc-remote-badname", wrongName), ExpectError: regexp.MustCompile(`(?is)Cannot reach the remote BuildKit`)},
			{
				Config: cfg("tfacc-remote", good),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("docker_buildx_builder.r", "id", addr),
					resource.TestMatchResourceAttr("docker_buildx_builder.r", "buildkit_version", regexp.MustCompile(`^v\d+\.\d+\.\d+`)),
					resource.TestCheckResourceAttrSet("docker_buildx_builder.r", "platforms.0"),
				),
			},
		},
	})
}
