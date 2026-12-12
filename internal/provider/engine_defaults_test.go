package provider

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"
)

func loadPodmanInspect(t *testing.T) container.InspectResponse {
	t.Helper()
	b, err := os.ReadFile("testdata/podman_container_inspect.json")
	if err != nil {
		t.Fatal(err)
	}
	var insp container.InspectResponse
	if err := json.Unmarshal(b, &insp); err != nil {
		t.Fatal(err)
	}
	return insp
}

func TestEngineKindOf(t *testing.T) {
	cases := []struct {
		name string
		v    client.ServerVersionResult
		want engineKind
	}{
		{"docker", client.ServerVersionResult{Platform: client.PlatformInfo{Name: "Docker Engine - Community"}}, engineDocker},
		{"podman component", client.ServerVersionResult{Components: []system.ComponentVersion{{Name: "Podman Engine"}}}, enginePodman},
		{"podman platform", client.ServerVersionResult{Platform: client.PlatformInfo{Name: "podman"}}, enginePodman},
		{"empty", client.ServerVersionResult{}, engineDocker},
	}
	for _, c := range cases {
		if got := engineKindOf(c.v); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// podmanImportedAttrs are the attributes Podman fills in itself; an import
// must leave every one at what the configuration (which sets none) holds.
func TestContainerPodmanImportEqualsApply(t *testing.T) {
	insp := loadPodmanInspect(t)
	imgCfg := &container.Config{Env: []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}, WorkingDir: "/"}
	imp := containerResourceModel{ID: types.StringNull(), Image: types.StringNull()}

	got := containerFromInspectOn(enginePodman, insp, imgCfg, imp)

	// Configured values only.
	if env := got.Env.Elements(); len(env) != 1 || env["FOO"].(types.String).ValueString() != "bar" {
		t.Errorf("env: %v", got.Env)
	}
	for name, v := range map[string]types.String{"hostname": got.Hostname, "pid_mode": got.PidMode, "uts_mode": got.UTSMode,
		"stop_signal": got.StopSignal, "working_dir": got.WorkingDir} {
		if !v.IsNull() {
			t.Errorf("%s leaked: %v", name, v)
		}
	}
	if !got.Annotations.IsNull() || !got.Tmpfs.IsNull() {
		t.Errorf("annotations=%v tmpfs=%v", got.Annotations, got.Tmpfs)
	}
	// Ports: the engine-allocated binding loses host_ip and host_port, the configured one keeps both.
	byPort := map[int64]containerPortModel{}
	for _, p := range got.Ports {
		byPort[p.ContainerPort.ValueInt64()] = p
	}
	if p := byPort[80]; !p.HostIP.IsNull() || !p.HostPort.IsNull() {
		t.Errorf("port 80: %+v", p)
	}
	if p := byPort[8080]; p.HostIP.ValueString() != "127.0.0.1" || p.HostPort.ValueInt64() != 8081 {
		t.Errorf("port 8080: %+v", p)
	}
	// tmpfs mount read from where Podman reports it, default mode dropped.
	if len(got.Mounts) != 1 {
		t.Fatalf("mounts: %+v", got.Mounts)
	}
	m := got.Mounts[0]
	if m.Type.ValueString() != "tmpfs" || m.Target.ValueString() != "/scratch" || m.TmpfsOptions == nil ||
		m.TmpfsOptions.SizeBytes.ValueInt64() != 1048576 || !m.TmpfsOptions.Mode.IsNull() {
		t.Errorf("tmpfs mount: %+v %+v", m, m.TmpfsOptions)
	}

}

// Docker import is unchanged by the table: its row is empty, and the same
// inspect read as Docker keeps everything.
func TestContainerDockerImportKeepsReportedValues(t *testing.T) {
	insp := loadPodmanInspect(t)
	imp := containerResourceModel{ID: types.StringNull(), Image: types.StringNull()}
	got := containerFromInspectOn(engineDocker, insp, &container.Config{}, imp)
	if got.PidMode.ValueString() != "private" || got.WorkingDir.ValueString() != "/" || got.Annotations.IsNull() {
		t.Errorf("docker row must not drop anything: pid=%v wd=%v ann=%v", got.PidMode, got.WorkingDir, got.Annotations)
	}
	if engineStripInspect(engineDocker, insp).HostConfig != insp.HostConfig {
		t.Error("docker strip must return the inspect untouched")
	}
}

// TestEngineStripPodmanHostUTS: a Podman node whose containers report host UTS
// (the harness node) adds the node's hostname, systemd annotations and
// io.container.manager on its own; none of them is the configuration's.
func TestEngineStripPodmanHostUTS(t *testing.T) {
	insp := container.InspectResponse{
		ID:     "0123456789abcdef0123",
		Config: &container.Config{Hostname: "podman"},
		HostConfig: &container.HostConfig{
			UTSMode: "host",
			Annotations: map[string]string{
				"io.container.manager":                 "libpod",
				"org.systemd.property.KillSignal":      "15",
				"org.systemd.property.TimeoutStopUSec": "uint64 10000000",
				"mine":                                 "kept",
			},
		},
	}
	out := engineStripInspect(enginePodman, insp)
	if out.Config.Hostname != "" || out.HostConfig.UTSMode != "" {
		t.Fatalf("hostname %q uts %q", out.Config.Hostname, out.HostConfig.UTSMode)
	}
	if len(out.HostConfig.Annotations) != 1 || out.HostConfig.Annotations["mine"] != "kept" {
		t.Fatalf("annotations %v", out.HostConfig.Annotations)
	}
	if k := engineStripInspect(engineDocker, insp); k.HostConfig.UTSMode != "host" || k.Config.Hostname != "podman" {
		t.Fatal("Docker import must not change")
	}
}
