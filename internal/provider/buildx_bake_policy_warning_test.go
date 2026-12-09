package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const bakePolicyWarnHCL = `
group "default" {
  targets = ["a", "b"]
}
target "a" {
  dockerfile-inline = "FROM scratch"
  policy            = [{ filename = "deny.rego" }]
}
target "b" {
  dockerfile-inline = "FROM scratch"
}
target "c" {
  dockerfile-inline = "FROM scratch"
  policy            = [{ filename = "deny.rego" }]
}
`

func bakeValidate(t *testing.T, vals map[string]tftypes.Value) action.ValidateConfigResponse {
	t.Helper()
	a := NewBuildxBakeAction().(*buildxBakeAction)
	var resp action.ValidateConfigResponse
	a.ValidateConfig(context.Background(), action.ValidateConfigRequest{Config: actTestConfig(t, a, vals)}, &resp)
	return resp
}

// TestBuildxBakePolicyWarning: plan time names each selected target that carries a policy.
func TestBuildxBakePolicyWarning(t *testing.T) {
	resp := bakeValidate(t, map[string]tftypes.Value{"content": actTfStr(bakePolicyWarnHCL)})
	if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("want one warning and no error: %v", resp.Diagnostics)
	}
	w := resp.Diagnostics.Warnings()[0]
	if w.Summary() != "Bake target policy is not evaluated" || !strings.Contains(w.Detail(), `"a"`) ||
		!strings.Contains(w.Detail(), "parsed but not evaluated") {
		t.Errorf("%s: %s", w.Summary(), w.Detail())
	}
	// b has no policy, c is not selected by the default group.
	if strings.Contains(w.Detail(), `"b"`) || strings.Contains(w.Detail(), `"c"`) {
		t.Errorf("names a target that is not selected or has no policy: %s", w.Detail())
	}
	// Selecting c by name names c only.
	resp = bakeValidate(t, map[string]tftypes.Value{"content": actTfStr(bakePolicyWarnHCL), "targets": actTfList("c")})
	if ws := resp.Diagnostics.Warnings(); len(ws) != 1 || !strings.Contains(ws[0].Detail(), `"c"`) || strings.Contains(ws[0].Detail(), `"a"`) {
		t.Errorf("targets=[c]: %v", resp.Diagnostics)
	}
}

// TestBuildxBakePolicyWarningQuiet: no warning without a policy, and none (nor an error) while an input is unknown or
// the definition cannot be read yet.
func TestBuildxBakePolicyWarningQuiet(t *testing.T) {
	cases := map[string]map[string]tftypes.Value{
		"no policy":       {"content": actTfStr("target \"default\" {\n dockerfile-inline = \"FROM scratch\"\n}\n")},
		"unknown content": {"content": tftypes.NewValue(tftypes.String, tftypes.UnknownValue)},
		"missing file":    {"files": actTfList("does-not-exist.hcl")},
		"unparsable":      {"content": actTfStr("target {{{")},
	}
	for name, vals := range cases {
		resp := bakeValidate(t, vals)
		if len(resp.Diagnostics) != 0 {
			t.Errorf("%s: %v", name, resp.Diagnostics)
		}
	}
}
