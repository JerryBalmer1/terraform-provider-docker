package provider

import (
	"net/netip"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
)

func podmanNetPrior(ipam, opts types.Map) networkResourceModel {
	return networkResourceModel{
		ID: types.StringValue("nid"), Name: types.StringValue("app"),
		IPAMOptions: ipam, Options: opts, Labels: types.MapNull(types.StringType),
	}
}

func TestPodmanNetworkIPAMDefaultOption(t *testing.T) {
	n := network.Inspect{ID: "nid", Name: "app", Driver: "bridge",
		IPAM: network.IPAM{Driver: "default", Options: map[string]string{"driver": "host-local"}}}
	got := networkFromInspect(n, podmanNetPrior(types.MapNull(types.StringType), types.MapNull(types.StringType)))
	if !got.IPAMOptions.IsNull() {
		t.Errorf("engine-default host-local must not appear when planned null: %v", got.IPAMOptions)
	}
	// Configured: kept as reported.
	cfg := stringMapValue(map[string]string{"driver": "host-local"}, false)
	got = networkFromInspect(n, podmanNetPrior(cfg, types.MapNull(types.StringType)))
	if len(got.IPAMOptions.Elements()) != 1 {
		t.Errorf("configured ipam option lost: %v", got.IPAMOptions)
	}
	// Docker control: a real option the config lacks is still reported.
	n.IPAM.Options = map[string]string{"driver": "host-local", "foo": "bar"}
	got = networkFromInspect(n, podmanNetPrior(types.MapNull(types.StringType), types.MapNull(types.StringType)))
	if len(got.IPAMOptions.Elements()) != 1 || got.IPAMOptions.Elements()["foo"] == nil {
		t.Errorf("real ipam option change must be reported: %v", got.IPAMOptions)
	}
}

func TestPodmanNetworkDroppedOption(t *testing.T) {
	icc := "com.docker.network.bridge.enable_icc"
	prior := podmanNetPrior(types.MapNull(types.StringType), stringMapValue(map[string]string{icc: "true"}, false))
	n := network.Inspect{ID: "nid", Name: "app", Driver: "bridge"}
	got, kept := networkFromInspectKept(n, prior)
	if v, ok := got.Options.Elements()[icc]; !ok || v.String() != `"true"` {
		t.Errorf("dropped option must keep the planned value: %v", got.Options)
	}
	if len(kept) != 1 || kept[0] != icc {
		t.Errorf("kept: %v", kept)
	}
	var d diag.Diagnostics
	networkWarnDroppedOptions(&d, kept)
	if d.WarningsCount() != 1 || d.HasError() {
		t.Errorf("want one warning: %v", d)
	}
	// Docker control: reported with a changed value is drift, no warning.
	n.Options = map[string]string{icc: "false"}
	got, kept = networkFromInspectKept(n, prior)
	if got.Options.Elements()[icc].String() != `"false"` || len(kept) != 0 {
		t.Errorf("real change must be reported: %v kept %v", got.Options, kept)
	}
	// An option that is not droppable is not kept.
	prior = podmanNetPrior(types.MapNull(types.StringType), stringMapValue(map[string]string{"other": "x"}, false))
	got, kept = networkFromInspectKept(network.Inspect{ID: "nid", Name: "app", Driver: "bridge"}, prior)
	if !got.Options.IsNull() || len(kept) != 0 {
		t.Errorf("other options stay drift: %v %v", got.Options, kept)
	}
}

func TestPodmanVolumeSizeOption(t *testing.T) {
	v := volume.Volume{Name: "vol", Driver: "local", Options: map[string]string{"SIZE": "0"}}
	prior := volumeResourceModel{Driver: types.StringValue("local"), DriverOpts: types.MapNull(types.StringType), Labels: types.MapNull(types.StringType)}
	got := volumeFromInspect(v, prior)
	if !got.DriverOpts.IsNull() {
		t.Errorf("engine SIZE must not appear when planned null: %v", got.DriverOpts)
	}
	// Other configured options plus engine SIZE: only the configured remain.
	v.Options = map[string]string{"SIZE": "0", "type": "tmpfs"}
	prior.DriverOpts = stringMapValue(map[string]string{"type": "tmpfs"}, false)
	got = volumeFromInspect(v, prior)
	if len(got.DriverOpts.Elements()) != 1 {
		t.Errorf("want only type: %v", got.DriverOpts)
	}
	// Configured SIZE is kept; an unconfigured real option is drift.
	prior.DriverOpts = stringMapValue(map[string]string{"SIZE": "0"}, false)
	v.Options = map[string]string{"SIZE": "0", "device": "/x"}
	got = volumeFromInspect(v, prior)
	if len(got.DriverOpts.Elements()) != 2 {
		t.Errorf("configured SIZE kept and real drift reported: %v", got.DriverOpts)
	}
}

// Podman reports the allocated host port and 0.0.0.0 in HostConfig.PortBindings
// for a block that left both unset; Docker reports them empty.
func TestPodmanContainerPortsAllocated(t *testing.T) {
	port := network.MustParsePort("8080/tcp")
	pm := network.PortMap{port: {{HostIP: netip.MustParseAddr("0.0.0.0"), HostPort: "38489"}}}
	prior := []containerPortModel{{ContainerPort: types.Int64Value(8080), HostPort: types.Int64Null(), HostIP: types.StringNull(), Protocol: types.StringValue("tcp")}}
	got := containerFlattenPorts(pm, prior)
	if len(got) != 1 || !got[0].HostPort.IsNull() || !got[0].HostIP.IsNull() {
		t.Fatalf("got %#v, want host_port and host_ip kept null", got)
	}
	// An import (no prior) still reports what the daemon allocated.
	got = containerFlattenPorts(pm, nil)
	if len(got) != 1 || got[0].HostPort.ValueInt64() != 38489 {
		t.Fatalf("import: got %#v", got)
	}
	// A configured host_port that differs is still drift.
	prior[0].HostPort = types.Int64Value(9000)
	got = containerFlattenPorts(pm, prior)
	if got[0].HostPort.ValueInt64() != 38489 {
		t.Fatalf("drift: got %#v", got)
	}
}
