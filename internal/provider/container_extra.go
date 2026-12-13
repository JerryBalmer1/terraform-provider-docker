package provider

// Pass 2: expand/flatten helpers for the docker_container attributes added
// in Pass 2 (hostname, dns, extra_hosts, devices, tty, stdin_open,
// stop_signal, stop_timeout, sysctls, security_opt, read_only, gpus). All of
// them are create-time only (ContainerUpdate cannot change them), so the
// schema marks them RequiresReplace; Read is prior-aware so daemon defaults
// never show as drift.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/moby/moby/api/types/container"
)

type containerDeviceModel struct {
	PathOnHost        types.String `tfsdk:"path_on_host"`
	PathInContainer   types.String `tfsdk:"path_in_container"`
	CgroupPermissions types.String `tfsdk:"cgroup_permissions"`
}

// containerDefaultDevicePerms is the cgroup permission string the docker CLI
// uses when none is given.
const containerDefaultDevicePerms = "rwm"

// containerGPUDriver is the device driver gpus requests go to (as in
// `docker run --gpus`).
const containerGPUDriver = "nvidia"

// containerExpandDevices builds HostConfig.Devices. path_in_container
// defaults to path_on_host and cgroup_permissions to "rwm", like `docker run --device`.
func containerExpandDevices(in []containerDeviceModel) ([]container.DeviceMapping, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]container.DeviceMapping, 0, len(in))
	for i, d := range in {
		host := d.PathOnHost.ValueString()
		if host == "" {
			return nil, fmt.Errorf("devices[%d].path_on_host is required", i)
		}
		dm := container.DeviceMapping{PathOnHost: host, PathInContainer: host, CgroupPermissions: containerDefaultDevicePerms}
		if v, ok := knownString(d.PathInContainer); ok && v != "" {
			dm.PathInContainer = v
		}
		if v, ok := knownString(d.CgroupPermissions); ok && v != "" {
			for _, c := range v {
				if c != 'r' && c != 'w' && c != 'm' {
					return nil, fmt.Errorf("devices[%d].cgroup_permissions %q: only the letters r, w and m are allowed", i, v)
				}
			}
			dm.CgroupPermissions = v
		}
		out = append(out, dm)
	}
	return out, nil
}

func containerDeviceKey(d containerDeviceModel) string {
	cp := d.PathInContainer.ValueString()
	if cp == "" {
		cp = d.PathOnHost.ValueString()
	}
	return d.PathOnHost.ValueString() + "|" + cp
}

// containerFlattenDevices maps HostConfig.Devices back to blocks, ordered like
// prior. path_in_container stays null when it equals path_on_host and the prior
// entry did not set it.
func containerFlattenDevices(in []container.DeviceMapping, prior []containerDeviceModel) []containerDeviceModel {
	priorCP := map[string]types.String{}
	for _, p := range prior {
		priorCP[containerDeviceKey(p)] = p.PathInContainer
	}
	got := make([]containerDeviceModel, 0, len(in))
	for _, d := range in {
		m := containerDeviceModel{
			PathOnHost:        types.StringValue(d.PathOnHost),
			PathInContainer:   types.StringValue(d.PathInContainer),
			CgroupPermissions: types.StringValue(d.CgroupPermissions),
		}
		if d.CgroupPermissions == "" {
			m.CgroupPermissions = types.StringValue(containerDefaultDevicePerms)
		}
		pcp, seen := priorCP[containerDeviceKey(m)]
		if d.PathInContainer == "" || (d.PathInContainer == d.PathOnHost && (!seen || !containerKnown(pcp))) {
			m.PathInContainer = types.StringNull()
		}
		got = append(got, m)
	}
	return containerOrderByPrior(prior, got, containerDeviceKey)
}

// containerExpandGPUs turns the gpus string into a DeviceRequest:
// "all" (every GPU), a positive count such as "2", or "device=0,1" (GPU
// indexes or UUIDs). Empty gives nil.
func containerExpandGPUs(s string) (*container.DeviceRequest, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	req := &container.DeviceRequest{Driver: containerGPUDriver, Capabilities: [][]string{{"gpu"}}}
	switch {
	case s == "all":
		req.Count = -1
	case strings.HasPrefix(s, "device="):
		for _, id := range strings.Split(strings.TrimPrefix(s, "device="), ",") {
			if id = strings.TrimSpace(id); id != "" {
				req.DeviceIDs = append(req.DeviceIDs, id)
			}
		}
		if len(req.DeviceIDs) == 0 {
			return nil, fmt.Errorf("gpus %q: device= needs at least one GPU index or UUID", s)
		}
	default:
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("gpus %q: want \"all\", a positive count, or \"device=<id>[,<id>...]\"", s)
		}
		req.Count = n
	}
	return req, nil
}

// containerIsGPURequest reports whether r asks for GPUs.
func containerIsGPURequest(r container.DeviceRequest) bool {
	for _, and := range r.Capabilities {
		for _, c := range and {
			if c == "gpu" {
				return true
			}
		}
	}
	return false
}

func containerGPUString(r container.DeviceRequest) string {
	switch {
	case len(r.DeviceIDs) > 0:
		return "device=" + strings.Join(r.DeviceIDs, ",")
	case r.Count < 0:
		return "all"
	default:
		return strconv.Itoa(r.Count)
	}
}

// containerFlattenGPUs reads the GPU device request back, keeping the prior
// spelling when it expands to the same request.
func containerFlattenGPUs(reqs []container.DeviceRequest, prior types.String) types.String {
	for _, r := range reqs {
		if !containerIsGPURequest(r) {
			continue
		}
		if p, ok := knownString(prior); ok {
			if want, err := containerExpandGPUs(p); err == nil && want != nil &&
				want.Count == r.Count && containerStringsEqual(want.DeviceIDs, r.DeviceIDs) {
				return prior
			}
		}
		return types.StringValue(containerGPUString(r))
	}
	return types.StringNull()
}

// containerHostnameRead reports the hostname, but null when the user did not
// set it and it is the daemon default (the first 12 characters of the ID).
func containerHostnameRead(prior types.String, got, containerID string) types.String {
	if containerKnown(prior) {
		return types.StringValue(got)
	}
	if got == "" || (len(containerID) >= 12 && got == containerID[:12]) {
		return types.StringNull()
	}
	return types.StringValue(got)
}

// containerStopTimeoutRead maps Config.StopTimeout to state. stop_timeout is
// Optional + Computed (Pass 5.3 Lane Z): some daemons (Docker Desktop 29.5)
// fill Config.StopTimeout themselves when the create request left it unset,
// and that value is reported rather than hidden, so an import reads the real
// value and an unset stop_timeout never yields an inconsistent result.
func containerStopTimeoutRead(got *int) types.Int64 {
	if got == nil {
		return types.Int64Null()
	}
	return types.Int64Value(int64(*got))
}

// containerSysctlsRead reports sysctls. Outside import only keys already in
// prior are reported, in case the daemon adds network-namespace sysctls.
func containerSysctlsRead(prior types.Map, got map[string]string, importing bool) types.Map {
	return containerMapValue(prior, containerSubtractDefaults(got, nil, containerMapKeys(prior), !importing))
}

// containerSecurityOptRead reports security options, keeping the prior set
// when it holds the same entries.
func containerSecurityOptRead(prior types.Set, got []string) types.Set {
	if containerKnown(prior) {
		p := containerSecurityOptNormalize(containerSetStrings(prior))
		g := containerSecurityOptNormalize(got)
		sort.Strings(p)
		sort.Strings(g)
		if containerStringsEqual(p, g) {
			return prior
		}
	}
	return containerSetValue(prior, got)
}

// containerSecurityOptNormalize spells the boolean no-new-privileges option one way. The docker CLI and Docker keep
// `no-new-privileges:true` (or `=true`) as given; Podman reports it as plain `no-new-privileges`.
func containerSecurityOptNormalize(in []string) []string {
	out := make([]string, 0, len(in))
	for _, o := range in {
		switch strings.ToLower(strings.TrimSpace(o)) {
		case "no-new-privileges:true", "no-new-privileges=true", "no-new-privileges:1", "no-new-privileges=1":
			o = "no-new-privileges"
		}
		out = append(out, o)
	}
	sort.Strings(out)
	return out
}

// ctrSystemPathsUnconfined is the security_opt entry the docker CLI handles
// client-side (`--security-opt systempaths=unconfined`).
const ctrSystemPathsUnconfined = "systempaths=unconfined"

// containerApplySystemPaths mirrors the docker CLI: a "systempaths=unconfined"
// security option is not sent to the daemon. It becomes HostConfig.MaskedPaths
// and ReadonlyPaths set to empty, non-nil slices (serialized as []), which is
// what disables the default masked and read-only paths. Explicit non-empty
// masked_paths / readonly_paths from the configuration are left alone.
func containerApplySystemPaths(hc *container.HostConfig) {
	kept := hc.SecurityOpt[:0:0]
	found := false
	for _, o := range hc.SecurityOpt {
		if strings.TrimSpace(o) == ctrSystemPathsUnconfined {
			found = true
			continue
		}
		kept = append(kept, o)
	}
	if !found {
		return
	}
	if len(kept) == 0 {
		kept = nil
	}
	hc.SecurityOpt = kept
	if len(hc.MaskedPaths) == 0 {
		hc.MaskedPaths = []string{}
	}
	if len(hc.ReadonlyPaths) == 0 {
		hc.ReadonlyPaths = []string{}
	}
}

// containerSecurityOptReadHC reports security_opt from an inspect result.
//   - systempaths=unconfined is never echoed by the daemon (it is applied as
//     empty MaskedPaths and ReadonlyPaths). When the prior set holds it and both
//     lists are empty, it is added back so the plan stays empty. Chosen over
//     reconstructing it from empty lists alone: an import cannot tell it from an
//     explicit empty masked_paths, and a configured value is the safe source.
//   - With no prior security_opt, the "label=disable" a privileged container
//     gets from the daemon is not reported (the plan left the attribute null).
func containerSecurityOptReadHC(prior types.Set, hc *container.HostConfig) types.Set {
	got := append([]string(nil), hc.SecurityOpt...)
	if containerKnown(prior) {
		for _, o := range containerSetStrings(prior) {
			if strings.TrimSpace(o) == ctrSystemPathsUnconfined && hc.MaskedPaths != nil && len(hc.MaskedPaths) == 0 &&
				hc.ReadonlyPaths != nil && len(hc.ReadonlyPaths) == 0 {
				got = append(got, o)
				break
			}
		}
	} else if hc.Privileged && len(got) == 1 && got[0] == "label=disable" {
		got = nil
	}
	return containerSecurityOptRead(prior, got)
}

// containerHostnameReadHC reports hostname. In host and container:<name>
// network modes the daemon reports the host's (or the joined container's)
// hostname for a container whose hostname was not set; that is not reported
// when the prior hostname is null.
func containerHostnameReadHC(prior types.String, got, containerID, networkMode string) types.String {
	if !containerKnown(prior) && (networkMode == "host" || strings.HasPrefix(networkMode, "container:")) {
		return types.StringNull()
	}
	return containerHostnameRead(prior, got, containerID)
}
