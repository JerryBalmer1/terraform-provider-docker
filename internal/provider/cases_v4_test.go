package provider

// Unit tests for kreuzwerker v4 changelog cases (reference/verification/kreuzwerker-changelog-cases.csv).

import (
	"testing"

	"github.com/moby/moby/api/types/network"
)

// TestCasesV4_volumesHostPathWins: kreuzwerker #930, a volumes entry with both host_path and volume_name set moves to
// a bind mount from host_path (not a named volume).
func TestCasesV4_volumesHostPathWins(t *testing.T) {
	raw := `{"id":"c1","name":"c","image":"nginx","volumes":[
{"container_path":"/data","from_container":"","host_path":"/srv/data","read_only":null,"selinux_relabel":"","volume_name":"named"}]}`
	got := kwValueGo(t, kwMoveContainer, kwPass5ContainerType, raw)
	mounts, _ := got["mounts"].([]any)
	if len(mounts) != 1 {
		t.Fatalf("mounts = %v, want one entry", got["mounts"])
	}
	m, _ := mounts[0].(map[string]any)
	if m["type"] != "bind" || m["source"] != "/srv/data" || m["target"] != "/data" {
		t.Errorf("mount = %v, want a bind of /srv/data at /data (host_path wins over volume_name)", m)
	}
}

// TestCasesV4_networkDataContainers: kreuzwerker #897, the docker_network data source reports every attached
// container with its name, endpoint, MAC and addresses.
func TestCasesV4_networkDataContainers(t *testing.T) {
	in := map[string]network.EndpointResource{"cid": {Name: "web", EndpointID: "ep1",
		MacAddress:  network.HardwareAddr{0x02, 0x42, 0xac, 0x13, 0x00, 0x02},
		IPv4Address: mustPrefix("172.19.0.2/16"), IPv6Address: mustPrefix("fd00::2/64")}}
	m := networkDataContainers(in)
	el, ok := m.Elements()["cid"]
	if !ok || len(m.Elements()) != 1 {
		t.Fatalf("containers = %v", m)
	}
	s := el.String()
	for _, want := range []string{`"name":"web"`, `"endpoint_id":"ep1"`, `"mac_address":"02:42:ac:13:00:02"`,
		`"ipv4_address":"172.19.0.2/16"`, `"ipv6_address":"fd00::2/64"`} {
		if !containsStr(s, want) {
			t.Errorf("container %s lacks %s", s, want)
		}
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
