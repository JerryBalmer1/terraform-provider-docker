package provider

// Acceptance tests that only make sense with a Linux client: they run from LinuxClientMatrix
// (build/linuxclientmatrix.tasks.ps1, TF_ACC_LINUX_CLIENT=1) inside a Linux container on the harness network, where
// DOCKER_HOST names the harness manager over tcp. Both tests reach that manager through a local relay, so the
// provider is configured by the client environment alone (no `host`, no DOCKER_HOST) and the daemon is the real one.

import (
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"golang.org/x/crypto/ssh/knownhosts"
)

func linuxClientPreCheck(t *testing.T) (managerAddr string) {
	t.Helper()
	testAccPreCheck(t)
	if os.Getenv("TF_ACC_LINUX_CLIENT") != "1" {
		t.Skip("TF_ACC_LINUX_CLIENT is not 1 (run through Invoke-Build LinuxClientMatrix); skipping")
	}
	u, err := url.Parse(os.Getenv("DOCKER_HOST"))
	if err != nil || u.Scheme != "tcp" || u.Host == "" {
		t.Skipf("DOCKER_HOST %q is not a tcp:// harness manager; skipping", os.Getenv("DOCKER_HOST"))
	}
	return u.Host
}

// TestAccConnectLinuxClient_socketDetectionRootless: no `host`, no DOCKER_HOST, no Docker context, and the only
// socket present is the rootless Docker path $XDG_RUNTIME_DIR/docker.sock (a relay to the harness manager). The
// provider must detect it and say so on docker_version.
func TestAccConnectLinuxClient_socketDetectionRootless(t *testing.T) {
	mgr := linuxClientPreCheck(t)
	runtimeDir := t.TempDir()
	sock := filepath.Join(runtimeDir, "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go relayTo(l, mgr)
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `data "docker_version" "v" {}`,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr("data.docker_version.v", "engine_host", "unix://"+sock),
				resource.TestMatchResourceAttr("data.docker_version.v", "engine_host_source", regexp.MustCompile(`(?i)rootless Docker`)),
			),
		}},
	})
}

// TestAccConnectLinuxClient_sshConfigAlias: the provider host is the bare alias ssh://tfalias; HostName, Port, User,
// IdentityFile all come from ~/.ssh/config of the Linux client. The harness has no sshd node, so the SSH server is the
// in-process one of the unit tests, forwarding to the real harness manager.
func TestAccConnectLinuxClient_sshConfigAlias(t *testing.T) {
	mgr := linuxClientPreCheck(t)
	home := hermeticSSH(t)
	pem, pub := newClientKey(t)
	srv := startTestSSHServer(t, mgr, pub)
	writeTestFile(t, filepath.Join(home, ".ssh", "id_tf"), pem)
	writeTestFile(t, filepath.Join(home, ".ssh", "config"), strings.Join([]string{
		"Host tfalias",
		"  HostName 127.0.0.1",
		"  Port " + strconv.Itoa(srv.Port),
		"  User " + testSSHUser,
		"  IdentityFile ~/.ssh/id_tf",
		"",
	}, "\n"))
	writeTestFile(t, filepath.Join(home, ".ssh", "known_hosts"),
		knownhosts.Line([]string{net.JoinHostPort("127.0.0.1", strconv.Itoa(srv.Port))}, srv.HostKey.PublicKey())+"\n")
	t.Setenv("DOCKER_HOST", "ssh://tfalias")
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `data "docker_version" "v" {}`,
			Check:  resource.TestCheckResourceAttrSet("data.docker_version.v", "id"),
		}},
	})
}

func relayTo(l net.Listener, addr string) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			up, err := net.Dial("tcp", addr)
			if err != nil {
				return
			}
			defer up.Close()
			go func() { _, _ = io.Copy(up, c) }()
			_, _ = io.Copy(c, up)
		}()
	}
}
