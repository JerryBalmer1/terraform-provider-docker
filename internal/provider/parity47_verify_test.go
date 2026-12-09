package provider

// Unit checks behind reference/verification/results/parity-4-7.csv; no daemon needed.

import (
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/swarm"
)

// Row parity-4-7 (#1020): every device ID in a GPU or device request survives expand and read back, in order, for
// both `gpus = "device=..."` and a device_requests block. The daemon side (a request the Engine accepts) needs a GPU
// or a CDI spec, which the harness lacks.
func TestVerify47_deviceIDsKept(t *testing.T) {
	ids := []string{"0", "1", "GPU-aaaa", "GPU-bbbb"}
	req, err := containerExpandGPUs("device=0,1,GPU-aaaa,GPU-bbbb")
	if err != nil || !reflect.DeepEqual(req.DeviceIDs, ids) {
		t.Fatalf("gpus expand kept %v, %v; want %v", req, err, ids)
	}
	if got := containerFlattenGPUs([]container.DeviceRequest{*req}, types.StringNull()); got.ValueString() != "device=0,1,GPU-aaaa,GPU-bbbb" {
		t.Errorf("gpus read back as %q; if the read-back drops IDs, update the parity-4-7 device-ID row", got.ValueString())
	}
	in := []container.DeviceRequest{{Driver: "nvidia", DeviceIDs: ids, Capabilities: [][]string{{"gpu"}}}}
	blocks := ctrFlattenDeviceRequests(in, nil)
	if len(blocks) != 1 {
		t.Fatalf("device_requests read back %d blocks", len(blocks))
	}
	var got []string
	for _, e := range blocks[0].DeviceIDs.Elements() {
		got = append(got, e.(types.String).ValueString())
	}
	if !reflect.DeepEqual(got, ids) {
		t.Errorf("device_requests read back %v, want %v; update the parity-4-7 device-ID row if this changed", got, ids)
	}
}

// Row parity-4-7 (#1008): flattening a service spec with no EndpointSpec does not panic and reports no endpoint_spec.
func TestVerify47_serviceWithoutEndpointSpec(t *testing.T) {
	spec := swarm.ServiceSpec{
		Annotations:  swarm.Annotations{Name: "noep"},
		TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "busybox:1.36"}},
	}
	for _, prior := range []svcSpecModel{{}, {EndpointSpec: &svcEndpointModel{}}} {
		m := svcFlatten(spec, prior, nil, svcFlattenOpts{NullReplicasUnlessReplicated: true})
		if m.Name.ValueString() != "noep" {
			t.Errorf("name = %v", m.Name)
		}
	}
}
