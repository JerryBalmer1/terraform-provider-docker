package provider

// ~/.ssh/config support for ssh:// hosts, in pure Go (github.com/kevinburke/ssh_config parses the file; no ssh
// binary is run). The file is consulted by sshConfigFrom for the target host and for every ProxyJump hop: Host
// aliases (patterns, wildcards, `Host *`, first match per keyword like OpenSSH), HostName, User, Port,
// IdentityFile, ProxyJump and Include. Precedence: explicit provider settings (the ssh block, user@host:port in
// the ssh:// URL) > the file > built-in defaults. Match blocks are not evaluated.

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	sshcfg "github.com/kevinburke/ssh_config"
)

// sshConfigFile is a parsed ssh_config (nil-safe: a nil *sshConfigFile knows nothing).
type sshConfigFile struct {
	path string
	cfg  *sshcfg.Config
}

// loadSSHConfigFile reads ~/.ssh/config. A missing file (or no home) is not an error and returns nil; an
// unreadable or malformed one is, and the error names the file.
func loadSSHConfigFile() (*sshConfigFile, error) {
	p := homePath(".ssh", "config")
	if p == "" {
		return nil, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading ssh config %s: %w", p, err)
	}
	cfg, err := sshcfg.DecodeBytes(b)
	if err != nil {
		return nil, fmt.Errorf("parsing ssh config %s: %w", p, err)
	}
	return &sshConfigFile{path: p, cfg: cfg}, nil
}

func (f *sshConfigFile) get(alias, key string) (string, error) {
	if f == nil {
		return "", nil
	}
	v, err := f.cfg.Get(alias, key)
	if err != nil {
		return "", fmt.Errorf("ssh config %s: %s for %q: %w", f.path, key, alias, err)
	}
	return strings.TrimSpace(v), nil
}

func (f *sshConfigFile) getAll(alias, key string) ([]string, error) {
	if f == nil {
		return nil, nil
	}
	v, err := f.cfg.GetAll(alias, key)
	if err != nil {
		return nil, fmt.Errorf("ssh config %s: %s for %q: %w", f.path, key, alias, err)
	}
	return v, nil
}

// sshFileHost is what the file says about one host name.
type sshFileHost struct {
	HostName   string
	User       string
	Port       int
	Identities []string // expanded paths
	ProxyJump  string   // "" or the raw value ("none" already mapped to "")
}

// lookup resolves alias against the file. localUser feeds the %u token.
func (f *sshConfigFile) lookup(alias, localUser string) (sshFileHost, error) {
	var h sshFileHost
	if f == nil {
		return h, nil
	}
	var err error
	if h.HostName, err = f.get(alias, "HostName"); err != nil {
		return h, err
	}
	if h.HostName != "" {
		h.HostName = strings.ReplaceAll(h.HostName, "%h", alias)
		h.HostName = strings.ReplaceAll(h.HostName, "%%", "%")
	}
	if h.User, err = f.get(alias, "User"); err != nil {
		return h, err
	}
	ps, err := f.get(alias, "Port")
	if err != nil {
		return h, err
	}
	if ps != "" {
		p, perr := strconv.Atoi(ps)
		if perr != nil || p <= 0 || p > 65535 {
			return h, fmt.Errorf("ssh config %s: bad Port %q for host %q", f.path, ps, alias)
		}
		h.Port = p
	}
	ids, err := f.getAll(alias, "IdentityFile")
	if err != nil {
		return h, err
	}
	host := h.HostName
	if host == "" {
		host = alias
	}
	for _, id := range ids {
		if strings.EqualFold(id, "none") {
			continue
		}
		h.Identities = append(h.Identities, expandSSHFileToken(id, alias, host, h.User, h.Port, localUser))
	}
	if h.ProxyJump, err = f.get(alias, "ProxyJump"); err != nil {
		return h, err
	}
	if strings.EqualFold(h.ProxyJump, "none") {
		h.ProxyJump = ""
	}
	return h, nil
}

// expandSSHFileToken expands ~ and the ssh_config tokens %d (home), %h (host name), %n (name as given), %p (port),
// %r (remote user), %u (local user) and %% in an IdentityFile value.
func expandSSHFileToken(v, alias, host, remoteUser string, port int, localUser string) string {
	home := homePath()
	if v == "~" || strings.HasPrefix(v, "~/") || strings.HasPrefix(v, `~\`) {
		if home != "" {
			v = filepath.Join(home, v[1:])
		}
	}
	if !strings.Contains(v, "%") {
		return v
	}
	ps := ""
	if port > 0 {
		ps = strconv.Itoa(port)
	} else {
		ps = strconv.Itoa(defaultSSHPort)
	}
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] != '%' || i+1 >= len(v) {
			b.WriteByte(v[i])
			continue
		}
		i++
		switch v[i] {
		case '%':
			b.WriteByte('%')
		case 'd':
			b.WriteString(home)
		case 'h':
			b.WriteString(host)
		case 'n':
			b.WriteString(alias)
		case 'p':
			b.WriteString(ps)
		case 'r':
			b.WriteString(remoteUser)
		case 'u':
			b.WriteString(localUser)
		default:
			b.WriteByte('%')
			b.WriteByte(v[i])
		}
	}
	return b.String()
}

// resolveSSHJumps resolves a ProxyJump list against the file: each hop name may be an alias (HostName, User, Port
// from the file), and a ProxyJump set for a hop in the file chains in front of it, like OpenSSH. defUser is the user
// for hops that name none and have none in the file. visited carries the names already on the chain (loop guard).
// The result is a normalized "user@host:port,..." string that sshConfig.hops() parses.
func resolveSSHJumps(f *sshConfigFile, jumps, defUser, localUser string, visited map[string]bool) ([]string, error) {
	var out []string
	for _, part := range strings.Split(jumps, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		u, name, p, err := parseSSHTarget(part)
		if err != nil {
			return nil, fmt.Errorf("ssh.proxy_jump: %w", err)
		}
		if visited[name] {
			return nil, fmt.Errorf("ssh.proxy_jump: jump host %q appears twice in the ProxyJump chain (loop)", name)
		}
		fh, err := f.lookup(name, localUser)
		if err != nil {
			return nil, err
		}
		if fh.ProxyJump != "" {
			v2 := make(map[string]bool, len(visited)+1)
			for k := range visited {
				v2[k] = true
			}
			v2[name] = true
			inner, err := resolveSSHJumps(f, fh.ProxyJump, defUser, localUser, v2)
			if err != nil {
				return nil, err
			}
			out = append(out, inner...)
		}
		host := name
		if fh.HostName != "" {
			host = fh.HostName
		}
		if u == "" {
			u = fh.User
		}
		if u == "" {
			u = defUser
		}
		if p == 0 {
			p = fh.Port
		}
		if p == 0 {
			p = defaultSSHPort
		}
		out = append(out, u+"@"+net.JoinHostPort(host, strconv.Itoa(p)))
	}
	return out, nil
}
