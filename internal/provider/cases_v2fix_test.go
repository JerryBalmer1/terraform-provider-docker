package provider

// Unit tests for kreuzwerker v2 Fix changelog cases (reference/verification/kreuzwerker-changelog-cases.csv).
// The acceptance counterparts are in cases_v2fix_acc_test.go.

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
)

// casesV2FixReplaces reports whether an attribute or block of a resource schema forces replacement, by asking its
// plan modifiers (RequiresReplace and its variants say "destroy and recreate").
func casesV2FixReplaces(t *testing.T, r resource.Resource, name string) bool {
	t.Helper()
	ctx := context.Background()
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	desc := func(ds ...string) bool {
		for _, d := range ds {
			if strings.Contains(d, "destroy and recreate") {
				return true
			}
		}
		return false
	}
	var ds []string
	switch a := sr.Schema.Attributes[name].(type) {
	case schema.StringAttribute:
		for _, m := range a.PlanModifiers {
			ds = append(ds, m.Description(ctx))
		}
	case schema.MapAttribute:
		for _, m := range a.PlanModifiers {
			ds = append(ds, m.Description(ctx))
		}
	}
	if b, ok := sr.Schema.Blocks[name].(schema.ListNestedBlock); ok {
		for _, m := range b.PlanModifiers {
			ds = append(ds, m.Description(ctx))
		}
	}
	if len(ds) == 0 {
		t.Fatalf("%T has no plan modifiers on %q", r, name)
	}
	return desc(ds...)
}

// casesV2FixObject builds a null object value of the schema's type with the given attributes set.
func casesV2FixObject(ctx context.Context, typ tftypes.Type, set map[string]tftypes.Value) tftypes.Value {
	o := typ.(tftypes.Object)
	vals := map[string]tftypes.Value{}
	for k, at := range o.AttributeTypes {
		vals[k] = tftypes.NewValue(at, nil)
	}
	for k, v := range set {
		vals[k] = v
	}
	return tftypes.NewValue(o, vals)
}

// casesV2FixFakeEngine answers every request with the status and body, so a client sees a daemon in trouble.
func casesV2FixFakeEngine(t *testing.T, status int) *providerData {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"message":"boom"}`))
	}))
	t.Cleanup(srv.Close)
	c, err := newDockerClient(endpointConfig{Host: "tcp://" + srv.Listener.Addr().String(), APIVersion: "1.47"})
	if err != nil {
		t.Fatal(err)
	}
	return &providerData{Client: c}
}

// casesV2FixRegistry runs a fake registry. challenge is the WWW-Authenticate value (it may use %s for the server
// URL); ok says whether a request's Authorization header is accepted; /token is the token endpoint.
func casesV2FixRegistry(t *testing.T, challenge func(base string) string, ok func(authz string) bool,
	token http.HandlerFunc) (*p3Registry, *httptest.Server) {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" || r.URL.Path == "/oauth2/token" {
			token(w, r)
			return
		}
		if !ok(r.Header.Get("Authorization")) {
			w.Header().Set("WWW-Authenticate", challenge("http://"+srv.Listener.Addr().String()))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"org/app","tags":["1"]}`))
	}))
	t.Cleanup(srv.Close)
	return &p3Registry{hc: srv.Client(), host: srv.Listener.Addr().String(), base: srv.URL, repo: "org/app"}, srv
}

// TestCasesV2Fix_ecrBasicChallenge: kreuzwerker v2.19.0-409 (ECR authentication). An ECR-style registry answers 401 with a
// Basic challenge and takes the registry_auth user/password (AWS + token); without credentials the error says so.
func TestCasesV2Fix_ecrBasicChallenge(t *testing.T) {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("AWS:ecr-token"))
	r, _ := casesV2FixRegistry(t, func(string) string { return `Basic realm="https://123.dkr.ecr.eu-west-1.amazonaws.com/"` },
		func(a string) bool { return a == want }, nil)
	r.user, r.pass = "AWS", "ecr-token"
	var out struct{ Name string }
	if _, err := r.getJSON(context.Background(), "/v2/org/app/tags/list", &out); err != nil || out.Name != "org/app" {
		t.Fatalf("basic challenge with AWS credentials: %v %+v", err, out)
	}
	anon, _ := casesV2FixRegistry(t, func(string) string { return `Basic realm="ecr"` }, func(a string) bool { return a == want }, nil)
	if _, err := anon.getJSON(context.Background(), "/v2/org/app/tags/list", &out); err == nil ||
		!strings.Contains(err.Error(), "requires basic auth") {
		t.Fatalf("basic challenge without credentials: %v", err)
	}
}

// TestCasesV2Fix_ghcrPATBearer: kreuzwerker v2.17.0-349 (ghcr.io authentication). A ghcr-style registry hands out a bearer token
// from a token endpoint that takes the PAT as the basic password and the pull scope of the repository.
func TestCasesV2Fix_ghcrPATBearer(t *testing.T) {
	var gotScope, gotService string
	pat := "Basic " + base64.StdEncoding.EncodeToString([]byte("octocat:ghp_pat"))
	r, _ := casesV2FixRegistry(t,
		func(base string) string {
			return `Bearer realm="` + base + `/token",service="ghcr.io",scope="repository:org/app:pull"`
		},
		func(a string) bool { return a == "Bearer ghcr-token" },
		func(w http.ResponseWriter, req *http.Request) {
			gotScope, gotService = req.URL.Query().Get("scope"), req.URL.Query().Get("service")
			if req.Header.Get("Authorization") != pat {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"token":"ghcr-token"}`))
		})
	r.user, r.pass = "octocat", "ghp_pat"
	var out struct{ Name string }
	if _, err := r.getJSON(context.Background(), "/v2/org/app/tags/list", &out); err != nil || out.Name != "org/app" {
		t.Fatalf("PAT bearer flow: %v %+v", err, out)
	}
	if gotScope != "repository:org/app:pull" || gotService != "ghcr.io" {
		t.Errorf("token request scope=%q service=%q", gotScope, gotService)
	}
	r2, _ := casesV2FixRegistry(t,
		func(base string) string { return `Bearer realm="` + base + `/token",service="ghcr.io"` },
		func(a string) bool { return a == "Bearer ghcr-token" },
		func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("Authorization") != pat {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"token":"ghcr-token"}`))
		})
	r2.user, r2.pass = "octocat", "wrong"
	if _, err := r2.getJSON(context.Background(), "/v2/org/app/tags/list", &out); err == nil {
		t.Error("a wrong PAT must fail the token fetch")
	}
}

// TestCasesV2Fix_acrIdentityTokenGap: kreuzwerker v2.22.0-451 (OAuth authorization for azurecr). The provider only runs the
// GET token flow with basic credentials. An ACR that takes basic credentials at /oauth2/token works; the OAuth refresh
// grant (POST /oauth2/token with an identity/refresh token, no password) is NOT implemented: registry_auth has
// no identity token, so such a registry fails. This test pins that gap: the row's answer is "no".
func TestCasesV2Fix_acrIdentityTokenGap(t *testing.T) {
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("sp-id:sp-secret"))
	mk := func(requireRefresh bool) *p3Registry {
		r, _ := casesV2FixRegistry(t,
			func(base string) string { return `Bearer realm="` + base + `/oauth2/token",service="acr.azurecr.io"` },
			func(a string) bool { return a == "Bearer acr-access" },
			func(w http.ResponseWriter, req *http.Request) {
				if requireRefresh && req.Method != http.MethodPost { // identity-token-only registry
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				if req.Header.Get("Authorization") != basic {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = w.Write([]byte(`{"access_token":"acr-access"}`))
			})
		return r
	}
	var out struct{ Name string }
	svc := mk(false)
	svc.user, svc.pass = "sp-id", "sp-secret"
	if _, err := svc.getJSON(context.Background(), "/v2/org/app/tags/list", &out); err != nil {
		t.Fatalf("ACR with service principal basic credentials: %v", err)
	}
	oauth := mk(true)
	oauth.user, oauth.pass = "00000000-0000-0000-0000-000000000000", "refresh-token"
	if _, err := oauth.getJSON(context.Background(), "/v2/org/app/tags/list", &out); err == nil {
		t.Error("the refresh-token grant is not implemented; if it is now, flip this test and the CSV row to yes")
	}
}

// TestCasesV2Fix_tagReadSourceGone: kreuzwerker v2.21.0-448 (remove reading part of docker_tag). Read with the source image
// gone and the target still present does not error and keeps the resource (it falls back to the recorded source ID).
func TestCasesV2Fix_tagReadSourceGone(t *testing.T) {
	ctx := context.Background()
	_, pd := tagFake(t, map[string]string{"t:1": "sha256:a"}) // source "app:1" no longer exists
	r := &tagResource{pd: pd}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	st := tagResourceModel{ID: types.StringValue("sha256:a"), SourceImage: types.StringValue("app:1"), TargetImage: types.StringValue("t:1"),
		SourceImageID: types.StringValue("sha256:a"), ImageRef: types.StringNull(), RepoDigests: types.ListNull(types.StringType),
		Triggers: types.MapNull(types.StringType)}
	st.contractSetNull()
	resp := resource.ReadResponse{State: tfState(t, sr, &st)}
	r.Read(ctx, resource.ReadRequest{State: tfState(t, sr, &st)}, &resp)
	if resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatalf("read with the source gone: diags=%v removed=%v", resp.Diagnostics, resp.State.Raw.IsNull())
	}
}

// TestCasesV2Fix_imageNameForcesReplacement: kreuzwerker v2.20.1-421 (ForceNew on docker_image name). Changing name
// forces replacement.
func TestCasesV2Fix_imageNameForcesReplacement(t *testing.T) {
	if !casesV2FixReplaces(t, NewImageResource(), "name") {
		t.Error("docker_image.name must carry RequiresReplace")
	}
}

// TestCasesV2Fix_labelsForceReplacement: kreuzwerker v2.12.0-152 (ForceNew on labels). Labels of docker_image, docker_container,
// docker_network and docker_volume cannot change in place, so each forces replacement, as the schemas document.
func TestCasesV2Fix_labelsForceReplacement(t *testing.T) {
	for name, r := range map[string]resource.Resource{"docker_container": NewContainerResource(), "docker_network": NewNetworkResource(),
		"docker_volume": NewVolumeResource()} {
		if !casesV2FixReplaces(t, r, "labels") {
			t.Errorf("%s.labels must carry RequiresReplace", name)
		}
	}
}

// TestCasesV2Fix_mountsForceReplacement: kreuzwerker v2.9.0-314 (changing mounts requires ForceNew). The mounts block of
// docker_container forces replacement.
func TestCasesV2Fix_mountsForceReplacement(t *testing.T) {
	if !casesV2FixReplaces(t, NewContainerResource(), "mounts") {
		t.Error("docker_container.mounts must carry RequiresReplace")
	}
}

// TestCasesV2Fix_imageInspectErrorSurfaces: kreuzwerker v2.18.1-407 (searchLocalImages error handling). An inspect error
// that is not 404 is a diagnostic, not "image gone": docker_image Read keeps the state and errors, and the docker_image
// data source errors.
func TestCasesV2Fix_imageInspectErrorSurfaces(t *testing.T) {
	ctx := context.Background()
	pd := casesV2FixFakeEngine(t, http.StatusInternalServerError)

	r := &imageResource{pd: pd}
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	raw := casesV2FixObject(ctx, sr.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, "sha256:abc")})
	st := tfsdk.State{Schema: sr.Schema, Raw: raw}
	rresp := resource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: raw}}
	r.Read(ctx, resource.ReadRequest{State: st}, &rresp)
	if !rresp.Diagnostics.HasError() || rresp.State.Raw.IsNull() {
		t.Errorf("docker_image Read on a 500: error=%v removed=%v", rresp.Diagnostics.HasError(), rresp.State.Raw.IsNull())
	}

	d := &imageDataSource{pd: pd}
	var dsr datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &dsr)
	cfg := casesV2FixObject(ctx, dsr.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{"name": tftypes.NewValue(tftypes.String, "app:1")})
	dresp := datasource.ReadResponse{State: tfsdk.State{Schema: dsr.Schema, Raw: tftypes.NewValue(dsr.Schema.Type().TerraformType(ctx), nil)}}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: dsr.Schema, Raw: cfg}}, &dresp)
	if !dresp.Diagnostics.HasError() {
		t.Error("docker_image data source on a 500 must error")
	}
}

// TestCasesV2Fix_flattenVolumeOptionsNilDriverConfig: kreuzwerker v2.16.0-315 (nil check of DriverConfig). Flattening a
// volume mount whose VolumeOptions.DriverConfig is nil does not panic and leaves driver_config null.
func TestCasesV2Fix_flattenVolumeOptionsNilDriverConfig(t *testing.T) {
	got := ctrFlattenVolumeOptions(&mount.VolumeOptions{NoCopy: true}, nil)
	if got == nil || got.DriverConfig != nil || !got.NoCopy.ValueBool() {
		t.Fatalf("flatten: %+v", got)
	}
	// A configured driver_config the daemon did not echo back is kept as the daemon's (empty) answer, also without a panic.
	prior := &ctrVolumeOptionsModel{NoCopy: types.BoolNull(), Labels: types.MapNull(types.StringType), Subpath: types.StringNull(),
		DriverConfig: &ctrDriverConfigModel{Name: types.StringValue("local"), Options: types.MapNull(types.StringType)}}
	if got := ctrFlattenVolumeOptions(&mount.VolumeOptions{}, prior); got == nil || got.DriverConfig == nil {
		t.Fatalf("flatten with prior driver_config: %+v", got)
	}
}

// TestCasesV2Fix_networkDataAuxAddress: kreuzwerker v2.9.0-fix-crash (crash copying the aux_address map) and v2.8.0-229
// (IPAM config read on the data source). The docker_network data source reports a pool with ip_range and
// aux_address, and a pool without aux addresses, without crashing.
func TestCasesV2Fix_networkDataAuxAddress(t *testing.T) {
	n := network.Inspect{ID: "nid", Name: "n", Driver: "bridge", Scope: "local", IPAM: network.IPAM{Driver: "default", Config: []network.IPAMConfig{
		{Subnet: mustPrefix("10.231.0.0/24"), IPRange: mustPrefix("10.231.0.0/25"), Gateway: mustAddr("10.231.0.1"),
			AuxAddress: map[string]netip.Addr{"host1": mustAddr("10.231.0.5"), "host2": mustAddr("10.231.0.6")}},
		{Subnet: mustPrefix("10.232.0.0/24")},
	}}}
	got := networkDataFromInspect(n, types.StringValue("n"))
	pools := got.IPAMConfig.Elements()
	if len(pools) != 2 {
		t.Fatalf("pools = %v", got.IPAMConfig)
	}
	p0, ok0 := pools[0].(types.Object)
	p1, ok1 := pools[1].(types.Object)
	if !ok0 || !ok1 {
		t.Fatalf("pool types %T %T", pools[0], pools[1])
	}
	aux, _ := p0.Attributes()["aux_address"].(types.Map)
	if aux.Elements()["host1"].String() != `"10.231.0.5"` || aux.Elements()["host2"].String() != `"10.231.0.6"` ||
		p0.Attributes()["ip_range"].String() != `"10.231.0.0/25"` || p0.Attributes()["gateway"].String() != `"10.231.0.1"` {
		t.Errorf("pool with aux addresses: %v", p0)
	}
	if aux1, _ := p1.Attributes()["aux_address"].(types.Map); len(aux1.Elements()) != 0 {
		t.Errorf("pool without aux addresses: %v", p1)
	}
}

// TestCasesV2Fix_envEmptyKeyGap: kreuzwerker v2.8.0-82 (map to slice expander dropped empty keys). We do NOT drop an empty
// key: containerEnvToSlice and svcEnvList both emit "=value" and the schema has no key validator, so the daemon decides.
// This test pins that gap (row answer "no"); nothing crashes and the other entries are intact.
func TestCasesV2Fix_envEmptyKeyGap(t *testing.T) {
	in := map[string]string{"": "x", "A": "1"}
	for name, got := range map[string][]string{"container": containerEnvToSlice(in), "service": svcEnvList(in)} {
		if len(got) != 2 || got[0] != "=x" || got[1] != "A=1" {
			t.Errorf("%s env = %q, want [=x A=1] (empty key is passed through)", name, got)
		}
	}
}

// TestCasesV2Fix_svcEnvEqualsInValue: kreuzwerker v2.8.0-193 (service env truncated for multiple delimiters). A service env
// value containing "=" survives the round trip through svcEnvList / svcEnvMap, and a value-less entry reads as "".
func TestCasesV2Fix_svcEnvEqualsInValue(t *testing.T) {
	in := map[string]string{"A": "1=x", "URL": "postgres://u:p@h/db?a=b&c=d", "EMPTY": ""}
	got := svcEnvMap(svcEnvList(in))
	for k, v := range in {
		if got[k] != v {
			t.Errorf("env[%s] = %q, want %q", k, got[k], v)
		}
	}
	if m := svcEnvMap([]string{"NOVALUE"}); m["NOVALUE"] != "" || len(m) != 1 {
		t.Errorf("value-less entry: %v", m)
	}
}
