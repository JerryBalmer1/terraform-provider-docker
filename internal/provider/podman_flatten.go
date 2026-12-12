package provider

import (
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Podman's Docker-compatible API reports a few values the configuration never
// set and drops a few it did set. Each helper keeps the planned (prior) value
// in those cases only; any other difference is still read as drift.

// networkIPAMEngineDefaults are IPAM options an engine adds on its own:
// Podman reports {"driver": "host-local"} for every network.
var networkIPAMEngineDefaults = map[string]string{"driver": "host-local"}

// networkDroppableOptions are driver options Podman accepts on create but does
// not report back from inspect.
var networkDroppableOptions = map[string]bool{"com.docker.network.bridge.enable_icc": true}

// volumeEngineDefaultOpts are driver options an engine adds to a volume the
// configuration did not give them: Podman reports a "SIZE" entry.
var volumeEngineDefaultOpts = map[string]bool{"SIZE": true}

// podmanDropUnsetKeys removes from got every entry drop selects whose key prior
// does not configure.
func podmanDropUnsetKeys(got map[string]string, prior types.Map, drop func(k, v string) bool) map[string]string {
	if len(got) == 0 {
		return got
	}
	have := containerMapKeys(prior)
	out := make(map[string]string, len(got))
	for k, v := range got {
		if !have[k] && drop(k, v) {
			continue
		}
		out[k] = v
	}
	return out
}

// networkIPAMOptionsRead returns the daemon's IPAM options minus engine
// defaults the prior value does not set.
func networkIPAMOptionsRead(prior types.Map, got map[string]string) map[string]string {
	return podmanDropUnsetKeys(got, prior, func(k, v string) bool {
		dv, ok := networkIPAMEngineDefaults[k]
		return ok && dv == v
	})
}

// volumeDriverOptsRead returns the daemon's volume options minus engine
// defaults the prior value does not set.
func volumeDriverOptsRead(prior types.Map, got map[string]string) map[string]string {
	return podmanDropUnsetKeys(got, prior, func(k, _ string) bool { return volumeEngineDefaultOpts[k] })
}

// networkOptionsKeepDropped re-adds the prior value of every droppable option
// the daemon no longer reports. It returns the merged map and the sorted names
// that were kept, so the caller can warn.
func networkOptionsKeepDropped(prior types.Map, got map[string]string) (map[string]string, []string) {
	if !containerKnown(prior) {
		return got, nil
	}
	var kept []string
	var out map[string]string
	for k, v := range prior.Elements() {
		if !networkDroppableOptions[k] {
			continue
		}
		if _, ok := got[k]; ok {
			continue
		}
		s, ok := v.(types.String)
		if !ok || s.IsNull() || s.IsUnknown() {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(got)+1)
			for gk, gv := range got {
				out[gk] = gv
			}
		}
		out[k] = s.ValueString()
		kept = append(kept, k)
	}
	if out == nil {
		return got, nil
	}
	sort.Strings(kept)
	return out, kept
}
