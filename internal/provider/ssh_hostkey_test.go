package provider

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func hostKeySigners(t *testing.T) (ed, ec, rs ssh.Signer) {
	t.Helper()
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(k any) ssh.Signer {
		s, err := ssh.NewSignerFromKey(k)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	return mk(edPriv), mk(ecPriv), mk(rsPriv)
}

func hostKeyConfig(srv *testSSHServer, kh string) *sshConfig {
	return &sshConfig{User: testSSHUser, Host: "127.0.0.1", Port: srv.Port, Password: testSSHPassword, KnownHostsFile: kh,
		Strict: true, ConnectTimeout: 5 * time.Second, RemoteSocket: defaultSSHRemoteSocket}
}

// A server with ONLY an ed25519 host key and a known_hosts line for it verifies.
func TestSSHHostKey_onlyEd25519(t *testing.T) {
	hermeticSSH(t)
	eng := fakeEngine(t)
	ed, _, _ := hostKeySigners(t)
	srv := startTestSSHServerKeys(t, eng.Listener.Addr().String(), nil, ed)
	kh := writeKnownHosts(t, map[string]ssh.PublicKey{srv.Addr: ed.PublicKey()})
	if v, err := sshPingVersion(t, hostKeyConfig(srv, kh)); err != nil || v != "ssh-fake-engine" {
		t.Fatalf("got %q, %v", v, err)
	}
}

// A server holding ed25519, ecdsa and rsa host keys verifies whichever ONE of them known_hosts lists. Before the fix
// only the ecdsa and rsa cases passed: x/crypto offers ecdsa and rsa before ed25519, so the server signed with one
// of those and knownhosts reported a mismatch against the recorded ed25519 key.
func TestSSHHostKey_severalServerKeysOneKnown(t *testing.T) {
	ed, ec, rs := hostKeySigners(t)
	for name, known := range map[string]ssh.Signer{"ed25519": ed, "ecdsa": ec, "rsa": rs} {
		t.Run(name, func(t *testing.T) {
			hermeticSSH(t)
			eng := fakeEngine(t)
			srv := startTestSSHServerKeys(t, eng.Listener.Addr().String(), nil, ec, rs, ed)
			kh := writeKnownHosts(t, map[string]ssh.PublicKey{srv.Addr: known.PublicKey()})
			if v, err := sshPingVersion(t, hostKeyConfig(srv, kh)); err != nil || v != "ssh-fake-engine" {
				t.Fatalf("known %s: got %q, %v", name, v, err)
			}
		})
	}
}

// Reproduces the cause at the library level: without HostKeyAlgorithms the default order selects ecdsa on a server
// that has both, so the ed25519-only known_hosts entry mismatches.
func TestSSHHostKey_defaultOrderPrefersEcdsa(t *testing.T) {
	ed, ec, _ := hostKeySigners(t)
	srv := startTestSSHServerKeys(t, "", nil, ed, ec)
	var offered string
	conn, err := net.Dial("tcp", srv.Addr)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = ssh.NewClientConn(conn, srv.Addr, &ssh.ClientConfig{
		User: testSSHUser, Auth: []ssh.AuthMethod{ssh.Password("x")}, Timeout: 3 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			offered = k.Type()
			return errors.New("stop")
		},
	})
	if err == nil || offered != ssh.KeyAlgoECDSA256 {
		t.Fatalf("default order offered %q (%v), want %s", offered, err, ssh.KeyAlgoECDSA256)
	}
}

func TestSSHHostKey_mismatchAndUnknown(t *testing.T) {
	hermeticSSH(t)
	eng := fakeEngine(t)
	ed, ec, rs := hostKeySigners(t)
	srv := startTestSSHServerKeys(t, eng.Listener.Addr().String(), nil, ed, ec, rs)
	// Different key of a type the server has: mismatch message.
	other, _, _ := hostKeySigners(t)
	kh := writeKnownHosts(t, map[string]ssh.PublicKey{srv.Addr: other.PublicKey()})
	_, err := sshPingVersion(t, hostKeyConfig(srv, kh))
	if err == nil || !strings.Contains(err.Error(), "host key mismatch") {
		t.Fatalf("want mismatch, got %v", err)
	}
	// Host not listed at all.
	kh = writeKnownHosts(t, map[string]ssh.PublicKey{"10.9.9.9:22": ed.PublicKey()})
	_, err = sshPingVersion(t, hostKeyConfig(srv, kh))
	if err == nil || !strings.Contains(err.Error(), "not in") {
		t.Fatalf("want not-in-known_hosts, got %v", err)
	}
}

func TestAlgorithmsForKeyType(t *testing.T) {
	if a := algorithmsForKeyType(ssh.KeyAlgoRSA); a[0] != ssh.KeyAlgoRSASHA512 || a[1] != ssh.KeyAlgoRSASHA256 {
		t.Errorf("rsa: %v", a)
	}
	if a := algorithmsForKeyType(ssh.KeyAlgoED25519); a[0] != ssh.KeyAlgoED25519 || a[1] != ssh.CertAlgoED25519v01 {
		t.Errorf("ed25519: %v", a)
	}
}
