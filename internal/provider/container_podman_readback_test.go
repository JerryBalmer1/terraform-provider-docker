package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
)

func TestContainerPodmanUlimitReadback(t *testing.T) {
	prior := []containerUlimitModel{{Name: types.StringValue("nofile"), Soft: types.Int64Value(1024), Hard: types.Int64Value(2048)}}

	podman := []*container.Ulimit{{Name: "RLIMIT_NOFILE", Soft: 1024, Hard: 2048}, {Name: "RLIMIT_NPROC", Soft: 1, Hard: 2}}
	got := containerFlattenUlimits(podman, prior, false)
	if len(got) != 1 || got[0].Name.ValueString() != "nofile" || got[0].Soft.ValueInt64() != 1024 {
		t.Errorf("podman ulimits: %+v", got)
	}

	// Docker shape: unchanged.
	docker := []*container.Ulimit{{Name: "nofile", Soft: 1024, Hard: 2048}, {Name: "nproc", Soft: 1, Hard: 2}}
	got = containerFlattenUlimits(docker, prior, false)
	if len(got) != 1 || got[0].Name.ValueString() != "nofile" {
		t.Errorf("docker ulimits: %+v", got)
	}
	// Importing keeps the daemon's names.
	got = containerFlattenUlimits(podman, nil, true)
	if len(got) != 2 || got[0].Name.ValueString() != "RLIMIT_NOFILE" {
		t.Errorf("import ulimits: %+v", got)
	}
}

func TestContainerPodmanTmpfsReadback(t *testing.T) {
	prior := []containerMountModel{
		{Type: types.StringValue("volume"), Source: types.StringValue("v1"), Target: types.StringValue("/v"), ReadOnly: types.BoolValue(false), SelinuxRelabel: types.StringNull()},
		{Type: types.StringValue("tmpfs"), Source: types.StringNull(), Target: types.StringValue("/t"), ReadOnly: types.BoolValue(false), SelinuxRelabel: types.StringNull(),
			TmpfsOptions: &ctrTmpfsOptionsModel{SizeBytes: types.Int64Value(1 << 20), Mode: types.StringValue("1777"), Options: types.ListNull(ctrTmpfsOptionsType)}},
	}
	vol := mount.Mount{Type: mount.TypeVolume, Source: "v1", Target: "/v"}

	// Podman: tmpfs only under HostConfig.Tmpfs.
	in := ctrMergeTmpfs([]mount.Mount{vol}, map[string]string{"/t": "rw,noexec,size=1048576,mode=1777"}, prior)
	got := containerFlattenMounts(in, nil, prior)
	if len(got) != 2 {
		t.Fatalf("podman mounts: %+v", got)
	}
	g := got[1]
	if g.Type.ValueString() != "tmpfs" || g.Target.ValueString() != "/t" || g.TmpfsOptions == nil ||
		g.TmpfsOptions.SizeBytes.ValueInt64() != 1<<20 || g.TmpfsOptions.Mode.ValueString() != "1777" {
		t.Errorf("podman tmpfs mount: %+v %+v", g, g.TmpfsOptions)
	}
	if ctrParseSize("1m") != 1<<20 {
		t.Error("size suffix")
	}

	// Docker: tmpfs already in Mounts, HostConfig.Tmpfs empty; output unchanged.
	dm := []mount.Mount{vol, {Type: mount.TypeTmpfs, Target: "/t", TmpfsOptions: &mount.TmpfsOptions{SizeBytes: 1 << 20, Mode: ctrFileMode(0o1777)}}}
	if same := ctrMergeTmpfs(dm, nil, prior); len(same) != 2 {
		t.Errorf("docker no-op: %+v", same)
	}
	// Present in both: not duplicated.
	if both := ctrMergeTmpfs(dm, map[string]string{"/t": "size=1"}, prior); len(both) != 2 {
		t.Errorf("duplicate: %+v", both)
	}
	// Not configured: not invented.
	if extra := ctrMergeTmpfs([]mount.Mount{vol}, map[string]string{"/other": "size=1"}, prior); len(extra) != 1 {
		t.Errorf("invented: %+v", extra)
	}
}
