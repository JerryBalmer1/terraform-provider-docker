package provider

// Unit checks behind reference/verification/results/connect.csv.

import (
	"context"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/moby/moby/client"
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

// TestConnectVerify_sshConfigAliasNotHonored: a Host alias defined only in ~/.ssh/config is NOT resolved. The ssh
// transport is pure Go and never reads ssh_config (only default identity files), so an alias fails to connect.
// Passing means the alias was rejected; if the provider ever learns ssh_config this test fails and the row flips.
func TestConnectVerify_sshConfigAliasNotHonored(t *testing.T) {
	home := hermeticSSH(t)
	eng := fakeEngine(t)
	srv := startTestSSHServer(t, eng.Listener.Addr().String(), nil)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	port := srv.Addr[strings.LastIndex(srv.Addr, ":")+1:]
	cfg := strings.Join([]string{"Host tfalias", "  HostName 127.0.0.1", "  Port " + port, "  User " + testSSHUser, ""}, "\n")
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	sc := &sshConfig{User: testSSHUser, Host: "tfalias", Port: 22, Password: testSSHPassword,
		ConnectTimeout: 3 * time.Second, RemoteSocket: defaultSSHRemoteSocket}
	if v, err := sshPingVersion(t, sc); err == nil {
		t.Fatalf("alias resolved through ~/.ssh/config (version %q): the row's claim changed", v)
	}
}

// TestConnectVerify_httpsProxy: with HTTPS_PROXY set the TLS Engine connection goes through the proxy (an in-process
// CONNECT proxy counts the tunnels) and the call succeeds. The host name used (example.com, in the test server's
// certificate) is not routable from here, so a direct connection could not have worked. Go reads the proxy
// environment once per process, so the client half runs in a child process of this test binary.
func TestConnectVerify_httpsProxy(t *testing.T) {
	if os.Getenv("TPD_CONNECT_PROXY_CHILD") == "1" {
		ca, port := os.Getenv("TPD_CONNECT_CA"), os.Getenv("TPD_CONNECT_PORT")
		c, err := newDockerClient(endpointConfig{Host: "tcp://example.com:" + port, CA: ca})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		v, err := c.ServerVersion(ctx, client.ServerVersionOptions{})
		if err != nil || v.Version != "ssh-fake-engine" {
			t.Fatalf("through the proxy: %q, %v", v.Version, err)
		}
		return
	}
	eng := httptest.NewUnstartedServer(fakeEngine(t).Config.Handler)
	eng.StartTLS()
	t.Cleanup(eng.Close)
	_, port, _ := net.SplitHostPort(eng.Listener.Addr().String())
	var tunnels atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		up, err := net.Dial("tcp", eng.Listener.Addr().String())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		tunnels.Add(1)
		cc, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			up.Close()
			return
		}
		_, _ = io.WriteString(cc, "HTTP/1.1 200 Connection established\r\n\r\n")
		go func() { _, _ = io.Copy(up, cc); up.Close() }()
		go func() { _, _ = io.Copy(cc, up); cc.Close() }()
	}))
	t.Cleanup(proxy.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	crt := eng.TLS.Certificates[0].Certificate[0]
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: crt}), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestConnectVerify_httpsProxy$", "-test.v")
	cmd.Env = append(os.Environ(), "TPD_CONNECT_PROXY_CHILD=1", "TPD_CONNECT_CA="+ca, "TPD_CONNECT_PORT="+port,
		"HTTPS_PROXY="+proxy.URL, "https_proxy="+proxy.URL, "NO_PROXY=", "no_proxy=", "TF_ACC=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	if tunnels.Load() < 1 {
		t.Fatalf("the request did not go through the proxy\n%s", out)
	}
}
