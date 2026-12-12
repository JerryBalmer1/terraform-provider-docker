package provider

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/crypto/ssh"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeSSHConfig(t *testing.T, home string, lines ...string) {
	t.Helper()
	writeTestFile(t, filepath.Join(home, ".ssh", "config"), strings.Join(lines, "\n")+"\n")
}

func noEnv(string) string { return "" }

// A Host pattern and Host * work, the file's Port/User/HostName apply, and the key from IdentityFile
// authenticates (no password, no default key in ~).
func TestSSHConfigFile_patternAndIdentity(t *testing.T) {
	home := hermeticSSH(t)
	eng := fakeEngine(t)
	pem, pub := newClientKey(t)
	srv := startTestSSHServer(t, eng.Listener.Addr().String(), pub)
	writeTestFile(t, filepath.Join(home, "k", "id"), pem)
	writeSSHConfig(t, home,
		"Host web-*",
		"  HostName 127.0.0.1",
		"  Port "+strconv.Itoa(srv.Port),
		"Host *",
		"  User "+testSSHUser,
		"  IdentityFile ~/k/id",
		"  User ignored-second-value", // first match per keyword wins
	)
	sc, err := sshConfigFrom(nil, "ssh://web-1", noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Host != "127.0.0.1" || sc.Port != srv.Port || sc.User != testSSHUser {
		t.Fatalf("resolved %+v", sc)
	}
	sc.KnownHostsFile = writeKnownHosts(t, map[string]ssh.PublicKey{srv.Addr: srv.HostKey.PublicKey()})
	sc.ConnectTimeout = 5 * time.Second
	if v, err := sshPingVersion(t, sc); err != nil || v != "ssh-fake-engine" {
		t.Fatalf("got %q, %v", v, err)
	}
}

// A jump host that is itself an alias with its own ProxyJump chains in front of it; the user of a bare hop comes
// from the file, and an Include'd file is read.
func TestSSHConfigFile_chainedJumpsAndInclude(t *testing.T) {
	home := hermeticSSH(t)
	eng := fakeEngine(t)
	pem, pub := newClientKey(t)
	target := startTestSSHServer(t, eng.Listener.Addr().String(), pub)
	j1 := startTestSSHServer(t, "", pub)
	j2 := startTestSSHServer(t, "", pub)
	writeTestFile(t, filepath.Join(home, "k", "id"), pem)
	inc := filepath.Join(home, "extra.conf")
	writeTestFile(t, inc, strings.Join([]string{
		"Host j2", "  HostName 127.0.0.1", "  Port " + strconv.Itoa(j2.Port), "  ProxyJump j1", "",
	}, "\n"))
	writeSSHConfig(t, home,
		"Include "+filepath.ToSlash(inc),
		"Host j1", "  HostName 127.0.0.1", "  Port "+strconv.Itoa(j1.Port),
		"Host app", "  HostName 127.0.0.1", "  Port "+strconv.Itoa(target.Port), "  ProxyJump j2",
		"Host *", "  User "+testSSHUser, "  IdentityFile "+filepath.ToSlash(filepath.Join(home, "k", "id")),
	)
	sc, err := sshConfigFrom(nil, "app", noEnv)
	if err == nil {
		t.Fatal("a bare host without ssh:// must not be an ssh endpoint without ssh.host")
	}
	sc, err = sshConfigFrom(nil, "ssh://app", noEnv)
	if err != nil {
		t.Fatal(err)
	}
	hops, err := sc.hops()
	if err != nil || len(hops) != 3 || hops[0].Addr != j1.Addr || hops[1].Addr != j2.Addr || hops[2].Addr != target.Addr {
		t.Fatalf("hops %+v %v", hops, err)
	}
	sc.KnownHostsFile = writeKnownHosts(t, map[string]ssh.PublicKey{
		target.Addr: target.HostKey.PublicKey(), j1.Addr: j1.HostKey.PublicKey(), j2.Addr: j2.HostKey.PublicKey()})
	sc.ConnectTimeout = 5 * time.Second
	if v, err := sshPingVersion(t, sc); err != nil || v != "ssh-fake-engine" {
		t.Fatalf("got %q, %v", v, err)
	}
}

func TestSSHConfigFile_precedence(t *testing.T) {
	home := hermeticSSH(t)
	writeSSHConfig(t, home,
		"Host box", "  HostName real.example", "  User fileuser", "  Port 2200", "  IdentityFile ~/file_key", "  ProxyJump filejump",
		"Host filejump", "  HostName fj.example",
	)
	// File only.
	c, err := sshConfigFrom(nil, "ssh://box", func(k string) string { return map[string]string{"USER": "envuser"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "real.example" || c.User != "fileuser" || c.Port != 2200 || c.FileIdentities != filepath.Join(home, "file_key") ||
		c.ProxyJump != "fileuser@fj.example:22" {
		t.Errorf("file only: %+v", c)
	}
	// URL user and port win over the file; HostName still applies.
	c, err = sshConfigFrom(nil, "ssh://urluser@box:2300", noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if c.User != "urluser" || c.Port != 2300 || c.Host != "real.example" {
		t.Errorf("url wins: %+v", c)
	}
	// ssh block wins over the file for user, port, identity file and proxy_jump.
	m := &sshModel{}
	m.User = types.StringValue("blockuser")
	m.Port = types.Int64Value(2400)
	m.IdentityFile = types.StringValue("/explicit/key")
	m.ProxyJump = types.StringValue("bj@bastion:2222")
	m.Host = types.StringValue("box")
	c, err = sshConfigFrom(m, "", noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if c.User != "blockuser" || c.Port != 2400 || c.IdentityFile != "/explicit/key" || c.FileIdentities != "" ||
		c.ProxyJump != "bj@bastion:2222" {
		t.Errorf("block wins: %+v", c)
	}
	// The file wins over the environment user; a host the file does not know keeps the old defaults.
	c, err = sshConfigFrom(nil, "ssh://other", func(k string) string { return map[string]string{"USER": "envuser"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.User != "envuser" || c.Port != 22 || c.Host != "other" || c.ProxyJump != "" {
		t.Errorf("unknown host: %+v", c)
	}
}

func TestSSHConfigFile_ProxyJumpNoneAndLoop(t *testing.T) {
	home := hermeticSSH(t)
	writeSSHConfig(t, home,
		"Host a", "  ProxyJump b", "Host b", "  ProxyJump a",
		"Host c", "  ProxyJump none",
		"Host *", "  ProxyJump zz",
	)
	if _, err := sshConfigFrom(nil, "ssh://u@a", noEnv); err == nil || !strings.Contains(err.Error(), "loop") {
		t.Errorf("want a loop error, got %v", err)
	}
	c, err := sshConfigFrom(nil, "ssh://u@c", noEnv)
	if err != nil || c.ProxyJump != "" {
		t.Errorf("ProxyJump none: %+v %v", c, err)
	}
}

func TestSSHConfigFile_malformed(t *testing.T) {
	home := hermeticSSH(t)
	// The parser is lenient; an Include that cannot be read (here a directory) is a parse error.
	dir := filepath.Join(home, "adir")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSSHConfig(t, home, "Host good", "  User x", "Include "+filepath.ToSlash(dir))
	_, err := sshConfigFrom(nil, "ssh://u@h", noEnv)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(home, ".ssh", "config")) {
		t.Fatalf("want an error naming the file, got %v", err)
	}
	// Bad Port value is also an error naming the file.
	writeSSHConfig(t, home, "Host h", "  Port banana")
	if _, err := sshConfigFrom(nil, "ssh://u@h", noEnv); err == nil || !strings.Contains(err.Error(), "config") {
		t.Fatalf("want a bad Port error, got %v", err)
	}
}

func TestSSHConfigFile_absentIsFine(t *testing.T) {
	hermeticSSH(t)
	c, err := sshConfigFrom(nil, "ssh://u@h", noEnv)
	if err != nil || c.Host != "h" || c.Port != 22 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestExpandSSHFileToken(t *testing.T) {
	home := hermeticSSH(t)
	got := expandSSHFileToken("%d/k_%h_%r_%u_%n_%p_%%", "alias", "real", "ruser", 2200, "luser")
	want := home + "/k_real_ruser_luser_alias_2200_%"
	if filepath.ToSlash(got) != filepath.ToSlash(want) {
		t.Errorf("got %q want %q", got, want)
	}
}
