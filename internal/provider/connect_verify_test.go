package provider

// Unit checks behind reference/verification/results/connect.csv.

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/moby/moby/client"
	"golang.org/x/crypto/ssh"
)

// TestConnectVerify_sshWithoutSSHBinary: the ssh transport is pure Go. With
// PATH pointing at an empty directory (no ssh, no ssh.exe) a password-auth
// connection and a ProxyJump two-hop connection to in-process SSH servers
// still reach the (fake) Engine.
func TestConnectVerify_sshWithoutSSHBinary(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("Path", t.TempDir())
	if p, err := exec.LookPath("ssh"); err == nil {
		t.Fatalf("an ssh binary is still on PATH: %s", p)
	}
	t.Run("password", TestSSHPasswordAuth)
	t.Run("proxyjump", TestSSHProxyJump)
	t.Run("key", TestSSHKeyAuth)
}

// TestConnectVerify_noPerResourceDaemon: one provider block, one daemon. Apart
// from docker_swarm_node (host of the joining node) no resource or data source
// takes an argument that selects another daemon, so several daemons need
// provider aliases. Passing documents exactly that.
func TestConnectVerify_noPerResourceDaemon(t *testing.T) {
	ctx := context.Background()
	p := New("test")()
	banned := map[string]bool{"host": true, "docker_host": true, "daemon": true, "daemon_host": true,
		"endpoint": true, "context": true, "docker_context": true, "ssh_opts": true, "provider_host": true}
	var hits []string
	for _, f := range p.Resources(ctx) {
		r := f()
		var md resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "docker"}, &md)
		var sr resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &sr)
		for name := range sr.Schema.Attributes {
			if banned[name] {
				hits = append(hits, md.TypeName+"."+name)
			}
		}
	}
	for _, f := range p.DataSources(ctx) {
		d := f()
		var md datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "docker"}, &md)
		var sr datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &sr)
		for name := range sr.Schema.Attributes {
			if banned[name] {
				hits = append(hits, md.TypeName+"."+name)
			}
		}
	}
	sort.Strings(hits)
	// The only matches: docker_swarm_node.host is the Engine endpoint of the JOINING node (a second daemon, with its
	// own tls/ssh blocks), and docker_buildx_builder.endpoint is a BuildKit address, not an Engine. Anything else is new.
	want := []string{"docker_buildx_builder.endpoint", "docker_buildx_builder.endpoint", "docker_swarm_node.host"}
	if len(hits) != len(want) {
		t.Fatalf("attributes that look like a per-object daemon selector: %v, want exactly %v", hits, want)
	}
	for i := range want {
		if hits[i] != want[i] {
			t.Fatalf("attributes that look like a per-object daemon selector: %v, want exactly %v", hits, want)
		}
	}
}

// TestConnectVerify_unixSocket: unix:// reaches an Engine over a real AF_UNIX socket (a fake Engine served on a
// socket in a temp dir; the harness itself is TCP, so this is the only unix transport check).
func TestConnectVerify_unixSocket(t *testing.T) {
	eng := fakeEngine(t)
	dir, err := os.MkdirTemp("", "tpd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("cannot listen on a unix socket here: %v", err)
	}
	srv := &http.Server{Handler: eng.Config.Handler}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	sc := "unix://" + filepath.ToSlash(sock)
	c, err := newDockerClient(endpointConfig{Host: sc})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	v, err := c.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil || v.Version != "ssh-fake-engine" {
		t.Fatalf("over %s: %q, %v", sc, v.Version, err)
	}
}

// TestConnectVerify_sshConfigHonored: a Host alias, an IdentityFile and a jump host defined ONLY in ~/.ssh/config
// resolve and connect: ssh://tfalias reaches the (fake) Engine through the jump host with the file's key and
// user, nothing else configured. (Replaces the absent-row test sshConfigAliasNotHonored.)
func TestConnectVerify_sshConfigHonored(t *testing.T) {
	home := hermeticSSH(t)
	eng := fakeEngine(t)
	pem, pub := newClientKey(t)
	target := startTestSSHServer(t, eng.Listener.Addr().String(), pub)
	jump := startTestSSHServer(t, "", pub)
	writeTestFile(t, filepath.Join(home, "keys", "id_tf"), pem)
	writeTestFile(t, filepath.Join(home, ".ssh", "config"), strings.Join([]string{
		"Host tfjump",
		"  HostName 127.0.0.1",
		"  Port " + strconv.Itoa(jump.Port),
		"Host tfalias",
		"  HostName 127.0.0.1",
		"  Port " + strconv.Itoa(target.Port),
		"  IdentityFile %d/keys/id_tf",
		"  ProxyJump tfjump",
		"Host *",
		"  User " + testSSHUser,
		"",
	}, "\n"))
	sc, err := sshConfigFrom(nil, "ssh://tfalias", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	sc.KnownHostsFile = writeKnownHosts(t, map[string]ssh.PublicKey{target.Addr: target.HostKey.PublicKey(), jump.Addr: jump.HostKey.PublicKey()})
	sc.ConnectTimeout = 5 * time.Second
	if v, err := sshPingVersion(t, sc); err != nil || v != "ssh-fake-engine" {
		t.Fatalf("through the config file: %q, %v", v, err)
	}
	jump.mu.Lock()
	defer jump.mu.Unlock()
	if len(jump.tcpTargets) != 1 || jump.tcpTargets[0] != target.Addr {
		t.Errorf("jump host forwarded to %v, want [%s]", jump.tcpTargets, target.Addr)
	}
}
