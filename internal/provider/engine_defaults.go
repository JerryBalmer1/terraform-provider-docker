package provider

import (
	"context"
	"net/netip"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// engineKind names the engine behind the Docker-compatible API. It decides
// which values an import treats as the engine's own defaults (and so leaves
// out of the imported state) and which it reports.
type engineKind string

const (
	engineDocker engineKind = "docker"
	enginePodman engineKind = "podman"
)

// engineKindOf decides the kind from the version endpoint: Podman answers with
// a component named "Podman Engine" and a platform name containing "podman".
// Anything else, and any error, is Docker (the behaviour before this table).
func engineKindOf(v client.ServerVersionResult) engineKind {
	if strings.Contains(strings.ToLower(v.Platform.Name), "podman") {
		return enginePodman
	}
	for _, c := range v.Components {
		if strings.Contains(strings.ToLower(c.Name), "podman") {
			return enginePodman
		}
	}
	return engineDocker
}

// engineKindProbe asks the daemon which engine it is. A failed probe is Docker.
func engineKindProbe(ctx context.Context, c *client.Client) engineKind {
	if c == nil {
		return engineDocker
	}
	v, err := c.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return engineDocker
	}
	return engineKindOf(v)
}

// engineContainerDefaults lists what an engine puts into a container's
// inspect output that the configuration never asked for. Only an import
// consults it: with a prior state the unset rule (container_unset_rule.go)
// already keeps unconfigured attributes null. Every field is a plain value or
// list so a reviewer can read the whole engine on one screen.
type engineContainerDefaults struct {
	// EnvNames: environment variables the engine injects (any value).
	EnvNames []string
	// AnnotationPrefixes: HostConfig.Annotations keys the engine writes itself.
	AnnotationPrefixes []string
	// HostnameIsID: Config.Hostname is the first 12 characters of the ID.
	HostnameIsID bool
	// PidMode: the value reported for "no mode requested".
	PidMode string
	// UTSModes: the values reported for "no mode requested". Under host UTS the
	// hostname is the node's, never one the configuration set, so it is dropped too.
	UTSModes []string
	// StopSignals: Config.StopSignal values reported for "no signal set".
	StopSignals []string
	// WorkingDir: Config.WorkingDir reported when the image sets none.
	WorkingDir string
	// PortHostIPs: HostIP values reported for "any address".
	PortHostIPs []string
	// PortEphemeralMin: a host port at or above this was allocated by the
	// engine (the request was empty), so it is not reported.
	PortEphemeralMin int
	// TmpfsAsMounts: tmpfs mounts are reported only in HostConfig.Tmpfs
	// (target -> options) and become mounts blocks of type tmpfs.
	TmpfsAsMounts bool
	// TmpfsDefaultMode: the mode the engine gives a tmpfs mount that set none.
	TmpfsDefaultMode string
}

// engineDefaultsByKind is the one table. Docker's own defaults are removed by
// subtracting the image config and by containerHostnameRead, so its row is empty.
var engineDefaultsByKind = map[engineKind]engineContainerDefaults{
	engineDocker: {},
	enginePodman: {
		EnvNames:           []string{"HOME", "HOSTNAME", "container"},
		AnnotationPrefixes: []string{"io.podman.annotations.", "org.opencontainers.image.stopSignal", "run.oci.", "io.container.manager", "org.systemd.property."},
		HostnameIsID:       true,
		PidMode:            "private",
		UTSModes:           []string{"private", "host"}, // the harness Podman node (systemd PID 1) reports "host" for "no mode requested"
		StopSignals:        []string{"15", "SIGTERM"},
		WorkingDir:         "/",
		PortHostIPs:        []string{"0.0.0.0", "::"},
		PortEphemeralMin:   32768,
		TmpfsAsMounts:      true,
		TmpfsDefaultMode:   "1777",
	},
}

func inStrings(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// engineStripInspect returns insp without the values kind's row marks as the
// engine's own. The input is not modified. Docker (empty row) returns it as is.
func engineStripInspect(kind engineKind, insp container.InspectResponse) container.InspectResponse {
	d, ok := engineDefaultsByKind[kind]
	if !ok || reflect.DeepEqual(d, engineContainerDefaults{}) {
		return insp
	}
	if insp.Config != nil {
		cfg := *insp.Config
		var env []string
		for _, e := range cfg.Env {
			name, _, _ := strings.Cut(e, "=")
			if !inStrings(d.EnvNames, name) {
				env = append(env, e)
			}
		}
		cfg.Env = env
		if d.HostnameIsID && len(insp.ID) >= 12 && cfg.Hostname == insp.ID[:12] {
			cfg.Hostname = ""
		}
		if insp.HostConfig != nil && string(insp.HostConfig.UTSMode) == "host" && inStrings(d.UTSModes, "host") {
			cfg.Hostname = ""
		}
		if inStrings(d.StopSignals, cfg.StopSignal) {
			cfg.StopSignal = ""
		}
		if d.WorkingDir != "" && cfg.WorkingDir == d.WorkingDir {
			cfg.WorkingDir = ""
		}
		insp.Config = &cfg
	}
	if insp.HostConfig != nil {
		hc := *insp.HostConfig
		if len(hc.Annotations) > 0 {
			ann := map[string]string{}
			for k, v := range hc.Annotations {
				drop := false
				for _, p := range d.AnnotationPrefixes {
					if strings.HasPrefix(k, p) {
						drop = true
					}
				}
				if !drop {
					ann[k] = v
				}
			}
			hc.Annotations = nil
			if len(ann) > 0 {
				hc.Annotations = ann
			}
		}
		if d.PidMode != "" && string(hc.PidMode) == d.PidMode {
			hc.PidMode = ""
		}
		if inStrings(d.UTSModes, string(hc.UTSMode)) {
			hc.UTSMode = ""
		}
		hc.PortBindings = engineStripPorts(d, hc.PortBindings)
		if d.TmpfsAsMounts && len(hc.Tmpfs) > 0 {
			mounts := append([]mount.Mount(nil), hc.Mounts...)
			have := map[string]bool{}
			for _, m := range mounts {
				have[m.Target] = true
			}
			for _, t := range engineSortedKeys(hc.Tmpfs) {
				if !have[t] {
					mounts = append(mounts, engineTmpfsMount(d, t, hc.Tmpfs[t]))
				}
			}
			hc.Mounts, hc.Tmpfs = mounts, nil
		}
		insp.HostConfig = &hc
	}
	return insp
}

func engineStripPorts(d engineContainerDefaults, in network.PortMap) network.PortMap {
	if len(in) == 0 || (len(d.PortHostIPs) == 0 && d.PortEphemeralMin == 0) {
		return in
	}
	out := make(network.PortMap, len(in))
	for port, bs := range in {
		nb := make([]network.PortBinding, 0, len(bs))
		for _, b := range bs {
			if ip := addrString(b.HostIP); ip != "" && inStrings(d.PortHostIPs, ip) {
				b.HostIP = netip.Addr{}
			}
			if n, err := strconv.Atoi(b.HostPort); err == nil && d.PortEphemeralMin > 0 && n >= d.PortEphemeralMin {
				b.HostPort = ""
			}
			nb = append(nb, b)
		}
		out[port] = nb
	}
	return out
}

// engineTmpfsMount reads a HostConfig.Tmpfs entry (options such as
// "rw,noexec,size=1048576,mode=1777") as a tmpfs mount, leaving out the
// engine's default mode.
func engineTmpfsMount(d engineContainerDefaults, target, opts string) mount.Mount {
	to := ctrTmpfsFromOptions(opts)
	if d.TmpfsDefaultMode != "" {
		if def, err := ctrParseMode(d.TmpfsDefaultMode); err == nil && to.Mode == ctrFileMode(def) {
			to.Mode = 0
		}
	}
	return mount.Mount{Type: mount.TypeTmpfs, Target: target, TmpfsOptions: to}
}

func engineSortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
