package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestContainerImageIsIDOf(t *testing.T) {
	id := "sha256:f4e63144477be9062143e3039524363c35a09c1aaa816f2cefe5a9a417710e0a"
	for _, c := range []struct {
		ref  types.String
		id   string
		want bool
	}{
		{types.StringValue(id), id, true},
		{types.StringValue(id), id[len("sha256:"):], true},
		{types.StringValue(id[len("sha256:"):]), id, true},
		{types.StringValue("sha256:f4e63144477b"), id, true},
		{types.StringValue("sha256:f4e6314"), id, false},
		{types.StringValue("alpine:3.20"), id, false},
		{types.StringValue("deadbeefdeadbeef"), id, false},
		{types.StringValue("f4e63144477b-x"), id, false},
		{types.StringNull(), id, false},
		{types.StringUnknown(), id, false},
		{types.StringValue(id), "", false},
	} {
		if got := containerImageIsIDOf(c.ref, c.id); got != c.want {
			t.Errorf("containerImageIsIDOf(%v, %q) = %v, want %v", c.ref, c.id, got, c.want)
		}
	}
}

func TestContainerPodmanSecurityHardeningReadback(t *testing.T) {
	setOf := func(v ...string) types.Set {
		s, d := types.SetValueFrom(t.Context(), types.StringType, v)
		if d.HasError() {
			t.Fatal(d)
		}
		return s
	}
	podmanDrop := []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "NET_BIND_SERVICE", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}
	prior := setOf("ALL")
	if got := containerCapDropSet(prior, []string{"ALL"}, podmanDrop); !got.Equal(prior) {
		t.Errorf("cap_drop ALL read back as Podman's default list: got %v, want the prior", got)
	}
	if got := containerCapDropSet(prior, []string{"ALL"}, []string{"ALL"}); !got.Equal(prior) {
		t.Errorf("cap_drop ALL read back as ALL: got %v", got)
	}
	if got := containerCapDropSet(prior, []string{"ALL"}, []string{"SYS_ADMIN"}); got.Equal(prior) {
		t.Errorf("cap_drop ALL read back as SYS_ADMIN must be drift")
	}
	if got := containerCapDropSet(setOf("NET_RAW"), []string{"NET_RAW"}, podmanDrop); got.Equal(setOf("NET_RAW")) {
		t.Errorf("cap_drop NET_RAW read back as the whole default list must be drift")
	}
	sp := setOf("no-new-privileges:true")
	if got := containerSecurityOptRead(sp, []string{"no-new-privileges"}); !got.Equal(sp) {
		t.Errorf("no-new-privileges:true read back as no-new-privileges: got %v", got)
	}
	if got := containerSecurityOptRead(sp, []string{"apparmor=unconfined"}); got.Equal(sp) {
		t.Errorf("a different option must be drift")
	}
}
