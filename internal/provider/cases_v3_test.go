package provider

// Unit tests for kreuzwerker v3 changelog cases (reference/verification/kreuzwerker-changelog-cases.csv).

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// TestCasesV3_serviceHealthcheckTestOptional: kreuzwerker v3.9.0 #815 (id v3.9.0-815), healthcheck.test of
// docker_service is Optional, and a healthcheck block without it expands to a HealthConfig with only the other fields.
func TestCasesV3_serviceHealthcheckTestOptional(t *testing.T) {
	ctx := context.Background()
	var sr fwresource.SchemaResponse
	NewServiceResource().Schema(ctx, fwresource.SchemaRequest{}, &sr)
	hc, ok := sr.Schema.Blocks["healthcheck"].(schema.SingleNestedBlock)
	if !ok {
		t.Fatalf("healthcheck block missing or not a single nested block: %T", sr.Schema.Blocks["healthcheck"])
	}
	test, ok := hc.Attributes["test"].(schema.ListAttribute)
	if !ok || !test.Optional || test.Required {
		t.Fatalf("healthcheck.test = %+v, want Optional and not Required", hc.Attributes["test"])
	}
	m := svcTestModel()
	m.Healthcheck = &svcHealthModel{
		Test:     types.ListNull(types.StringType),
		Interval: durationValue{StringValue: types.StringValue("10s")},
		Retries:  types.Int64Value(3),
	}
	spec, diags := svcExpand(ctx, &m, svcTestLookup(), svcExpandOpts{FullName: "web"})
	if diags.HasError() {
		t.Fatal(diags)
	}
	got := spec.TaskTemplate.ContainerSpec.Healthcheck
	if got == nil || len(got.Test) != 0 || got.Interval.Seconds() != 10 || got.Retries != 3 {
		t.Errorf("HealthConfig = %+v, want no test, interval 10s, retries 3", got)
	}
}

// TestCasesV3_tagTriggersReplace: kreuzwerker v3.3.0 #702 (id v3.3.0-702), a change of docker_tag triggers plans a
// replacement (the attribute's plan modifiers require replace on a changed map) and an unchanged map does not.
func TestCasesV3_tagTriggersReplace(t *testing.T) {
	ctx := context.Background()
	var sr fwresource.SchemaResponse
	NewTagResource().Schema(ctx, fwresource.SchemaRequest{}, &sr)
	attrS, ok := sr.Schema.Attributes["triggers"].(schema.MapAttribute)
	if !ok || !attrS.Optional || len(attrS.PlanModifiers) == 0 {
		t.Fatalf("triggers = %+v, want an optional map with plan modifiers", sr.Schema.Attributes["triggers"])
	}
	obj := tftypes.NewValue(tftypes.Object{AttributeTypes: map[string]tftypes.Type{}}, map[string]tftypes.Value{})
	mk := func(v string) types.Map {
		return types.MapValueMust(types.StringType, map[string]attr.Value{"rev": types.StringValue(v)})
	}
	replaces := func(plan, state types.Map) bool {
		for _, pm := range attrS.PlanModifiers {
			req := planmodifier.MapRequest{Path: path.Root("triggers"), PlanValue: plan, StateValue: state,
				State: tfsdk.State{Raw: obj}, Plan: tfsdk.Plan{Raw: obj}}
			resp := &planmodifier.MapResponse{PlanValue: plan}
			pm.PlanModifyMap(ctx, req, resp)
			if resp.RequiresReplace {
				return true
			}
		}
		return false
	}
	if !replaces(mk("2"), mk("1")) {
		t.Error("changed triggers do not require replacement")
	}
	if replaces(mk("1"), mk("1")) {
		t.Error("unchanged triggers require replacement")
	}
}

// casesV3TokenRegistry serves a token endpoint and reports the query it saw and whether credentials came with it.
func casesV3TokenRegistry(t *testing.T, saw *map[string]string, basic *bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		q := map[string]string{}
		for k := range r.URL.Query() {
			q[k] = r.URL.Query().Get(k)
		}
		*saw = q
		_, _, *basic = r.BasicAuth()
		fmt.Fprint(w, `{"token":"anon123"}`)
	})
	return srv
}

// TestCasesV3_registryChallengeWithoutScope: kreuzwerker v3.5.0 "registries that return empty auth scope" (id
// v3.5.0-support-registries-that-return-empty-aut), a Bearer challenge with realm and service but no scope parameter
// still yields a token: the provider builds the scope itself from the repository.
func TestCasesV3_registryChallengeWithoutScope(t *testing.T) {
	var saw map[string]string
	var basic bool
	srv := casesV3TokenRegistry(t, &saw, &basic)
	ch := fmt.Sprintf(`Bearer realm="%s/token",service="reg.example"`, srv.URL)
	if _, p := registryImageParseChallenge(ch); p["scope"] != "" || p["realm"] == "" {
		t.Fatalf("challenge params = %v, want a realm and no scope", p)
	}
	got, err := registryImageAuthorize(context.Background(), srv.Client(), ch, "team/app", "u", "p")
	if err != nil || got != "Bearer anon123" {
		t.Fatalf("authorize = %q, %v", got, err)
	}
	if saw["service"] != "reg.example" || saw["scope"] != "repository:team/app:delete,pull" || !basic {
		t.Errorf("token request = %v basic=%v, want service, a provider-built scope and basic credentials", saw, basic)
	}
}

// TestCasesV3_registryAnonymousToken: kreuzwerker v3.2.0 #690 (id v3.2.0-690), ECR public. There is no public.ecr.aws
// special case: the generic Bearer flow gets an anonymous token (no credentials sent) from a fake registry that
// answers like public.ecr.aws does, with a realm, a service and no scope. The real public.ecr.aws is not contacted.
func TestCasesV3_registryAnonymousToken(t *testing.T) {
	var saw map[string]string
	var basic bool
	srv := casesV3TokenRegistry(t, &saw, &basic)
	ch := fmt.Sprintf(`Bearer realm="%s/token",service="public.ecr.aws"`, srv.URL)
	got, err := registryImageAuthorize(context.Background(), srv.Client(), ch, "docker/library/busybox", "", "")
	if err != nil || got != "Bearer anon123" {
		t.Fatalf("authorize = %q, %v", got, err)
	}
	if basic || saw["service"] != "public.ecr.aws" {
		t.Errorf("token request = %v basic=%v, want anonymous with service public.ecr.aws", saw, basic)
	}
}
