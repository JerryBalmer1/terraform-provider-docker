package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/moby/moby/api/types/container"
)

func TestContainerApplySystemPaths(t *testing.T) {
	hc := &container.HostConfig{SecurityOpt: []string{"systempaths=unconfined", "no-new-privileges:true"}}
	containerApplySystemPaths(hc)
	if len(hc.SecurityOpt) != 1 || hc.SecurityOpt[0] != "no-new-privileges:true" {
		t.Fatalf("SecurityOpt = %v", hc.SecurityOpt)
	}
	if hc.MaskedPaths == nil || len(hc.MaskedPaths) != 0 || hc.ReadonlyPaths == nil || len(hc.ReadonlyPaths) != 0 {
		t.Fatalf("paths = %#v / %#v, want empty non-nil", hc.MaskedPaths, hc.ReadonlyPaths)
	}
	only := &container.HostConfig{SecurityOpt: []string{"systempaths=unconfined"}}
	containerApplySystemPaths(only)
	if only.SecurityOpt != nil {
		t.Fatalf("SecurityOpt = %v, want nil", only.SecurityOpt)
	}
	none := &container.HostConfig{SecurityOpt: []string{"seccomp=unconfined"}}
	containerApplySystemPaths(none)
	if none.MaskedPaths != nil || none.ReadonlyPaths != nil || len(none.SecurityOpt) != 1 {
		t.Fatalf("untouched config changed: %#v", none)
	}
}

func ctrSet(v ...string) types.Set {
	e := make([]attr.Value, len(v))
	for i, s := range v {
		e[i] = types.StringValue(s)
	}
	return types.SetValueMust(types.StringType, e)
}

func TestContainerSecurityOptReadHC(t *testing.T) {
	// privileged, unset: daemon-added label=disable is hidden
	got := containerSecurityOptReadHC(types.SetNull(types.StringType), &container.HostConfig{Privileged: true, SecurityOpt: []string{"label=disable"}})
	if !got.IsNull() {
		t.Fatalf("got %v, want null", got)
	}
	// explicit value is reported
	prior := ctrSet("label=disable")
	got = containerSecurityOptReadHC(prior, &container.HostConfig{Privileged: true, SecurityOpt: []string{"label=disable"}})
	if !got.Equal(prior) {
		t.Fatalf("got %v, want %v", got, prior)
	}
	// non-privileged extra options are still reported when unset (drift)
	got = containerSecurityOptReadHC(types.SetNull(types.StringType), &container.HostConfig{SecurityOpt: []string{"label=disable"}})
	if got.IsNull() {
		t.Fatalf("non-privileged value hidden")
	}
	// systempaths=unconfined round-trips through empty paths
	prior = ctrSet("systempaths=unconfined")
	got = containerSecurityOptReadHC(prior, &container.HostConfig{MaskedPaths: []string{}, ReadonlyPaths: []string{}})
	if !got.Equal(prior) {
		t.Fatalf("got %v, want %v", got, prior)
	}
}

func TestContainerHostnameReadHC(t *testing.T) {
	null := types.StringNull()
	for _, m := range []string{"host", "container:abc"} {
		if got := containerHostnameReadHC(null, "myhost", "0123456789abcdef", m); !got.IsNull() {
			t.Fatalf("%s: got %v, want null", m, got)
		}
	}
	if got := containerHostnameReadHC(types.StringValue("web"), "web", "0123456789abcdef", "host"); got.ValueString() != "web" {
		t.Fatalf("explicit hostname lost: %v", got)
	}
	if got := containerHostnameReadHC(null, "myhost", "0123456789abcdef", "bridge"); got.ValueString() != "myhost" {
		t.Fatalf("bridge: got %v", got)
	}
}
