package provider

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// Docker socket detection. It runs only when nothing names a host (no `host`,
// `ssh` block, `context`, DOCKER_HOST, DOCKER_CONTEXT or `currentContext`;
// resolveEndpoint reports that as hostSourceDefault), at Configure and only
// while disable_docker_daemon_check is false (every candidate costs a ping, so
// with the check disabled the static default stays and nothing is probed).
// Validate does not run Configure and never probes.

// hostPodmanWindowsPipe is the pipe Podman's own Windows tutorial names for a
// machine whose forwarded docker_engine pipe is taken by another process:
// https://github.com/containers/podman/blob/main/docs/tutorials/podman-for-windows.md
// ("npipe:////./pipe/podman-machine-default", the default machine's name).
const (
	hostDockerDesktopPipe = "npipe:////./pipe/docker_engine"
	hostPodmanWindowsPipe = "npipe:////./pipe/podman-machine-default"
	hostProbeTimeout      = 2 * time.Second
)

// hostCandidate is one place a daemon may listen, with the rule text shown
// to the user.
type hostCandidate struct {
	host string
	rule string
}

// hostCandidates lists the candidates for an OS name, most restricted first.
// Linux and every other OS (macOS included, keeping the unix default) use the
// unix list; the two rootless entries need XDG_RUNTIME_DIR.
func hostCandidates(goos string, getenv func(string) string) []hostCandidate {
	if goos == "windows" {
		return []hostCandidate{
			{hostDockerDesktopPipe, "the Docker Desktop named pipe " + hostDockerDesktopPipe},
			{hostPodmanWindowsPipe, "the Podman machine named pipe " + hostPodmanWindowsPipe},
		}
	}
	var out []hostCandidate
	if xdg := getenv("XDG_RUNTIME_DIR"); xdg != "" {
		out = append(out,
			hostCandidate{"unix://" + filepath.ToSlash(filepath.Join(xdg, "docker.sock")),
				"rootless Docker socket $XDG_RUNTIME_DIR/docker.sock (" + filepath.ToSlash(filepath.Join(xdg, "docker.sock")) + ")"},
			hostCandidate{"unix://" + filepath.ToSlash(filepath.Join(xdg, "podman", "podman.sock")),
				"rootless Podman socket $XDG_RUNTIME_DIR/podman/podman.sock (" + filepath.ToSlash(filepath.Join(xdg, "podman", "podman.sock")) + ")"},
		)
	}
	return append(out,
		hostCandidate{"unix:///var/run/docker.sock", "system Docker socket /var/run/docker.sock"},
		hostCandidate{"unix:///run/podman/podman.sock", "system Podman socket /run/podman/podman.sock"},
	)
}

// detectDockerHost is the one place the default host is chosen. probe reports
// whether a candidate host exists and answers /_ping. It returns the first
// answering candidate, the rule that chose it, and every host that answered.
// With none answering it returns defaultDockerHostFor(goos), an empty rule and
// no list, so the existing preflight diagnostics apply.
func detectDockerHost(goos string, getenv func(string) string, probe func(host string) bool) (host, rule string, answered []string) {
	for _, c := range hostCandidates(goos, getenv) {
		if !probe(c.host) {
			continue
		}
		if host == "" {
			host, rule = c.host, c.rule
		}
		answered = append(answered, c.host)
	}
	if host == "" {
		return defaultDockerHostFor(goos), "", nil
	}
	return host, rule, answered
}

// probeDockerHost is the real probe: the socket file must exist (unix) and
// GET /_ping must answer 200 within hostProbeTimeout.
func probeDockerHost(host string) bool {
	proto, addr, ok := strings.Cut(host, "://")
	if !ok {
		return false
	}
	if proto == "unix" {
		if st, err := os.Stat(addr); err != nil || st.IsDir() {
			return false
		}
	}
	dial, err := daemonBaseDial(proto, addr)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), hostProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/_ping", nil)
	if err != nil {
		return false
	}
	hc := &http.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}, Timeout: hostProbeTimeout}
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// hostSourceDetected words HostSource for a detected host.
func hostSourceDetected(rule string) string {
	return "the detected default: " + rule + " (no `host`, `ssh` block, `context`, DOCKER_HOST, DOCKER_CONTEXT or `currentContext` set)"
}

// applyDetectedHost replaces the built-in default in ep by the detected host.
// It does nothing unless ep.HostSource is hostSourceDefault. It logs one
// tflog info line and adds one warning when more than one candidate answered.
func applyDetectedHost(ctx context.Context, ep *endpointConfig, goos string, getenv func(string) string, probe func(string) bool, diags *diag.Diagnostics) {
	if ep.HostSource != hostSourceDefault || ep.SSH != nil {
		return
	}
	host, rule, answered := detectDockerHost(goos, getenv, probe)
	if rule == "" {
		tflog.Info(ctx, "docker host: no Docker or Podman socket answered, using the built-in default", map[string]any{"host": host, "rule": hostSourceDefault})
		return
	}
	ep.Host, ep.HostSource, ep.HostCandidates = host, hostSourceDetected(rule), answered
	tflog.Info(ctx, "docker host detected", map[string]any{"host": host, "rule": rule, "candidates": answered})
	if len(answered) > 1 {
		diags.AddWarning("Several Docker sockets answered",
			fmt.Sprintf("No `host` is set, so the provider chose %s (%s). These sockets also answered: %s. To use another one, set `host` on the provider block (or DOCKER_HOST), for example host = %q.",
				host, rule, strings.Join(answered[1:], ", "), answered[len(answered)-1]))
	}
}
