package provider

// The structured `project` output (Q42): the loaded compose project as
// plain JSON values in compose-spec shape, which the outputs contract maps
// onto its fields (contract.go). compose-go serializes a few attributes in
// a shape other than the compose-spec one; composeProjectFixups converts
// those so no value is dropped.

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	ctypes "github.com/compose-spec/compose-go/v2/types"
)

// composeProjectValue returns the project as map[string]any. When the project
// cannot be encoded it returns just its name; use composeProjectValueErr to
// get the reason.
func composeProjectValue(p *ctypes.Project) map[string]any {
	out, err := composeProjectValueErr(p)
	if err != nil {
		return map[string]any{"name": p.Name}
	}
	return out
}

// composeSSHEntry is one build.ssh entry in the compose-spec list form:
// "id" or "id=path".
func composeSSHEntry(k ctypes.SSHKey) string {
	if k.Path == "" {
		return k.ID
	}
	return k.ID + "=" + k.Path
}

// composeProjectValueErr is composeProjectValue with the encode failure.
//
// compose-go v2.16.2 SSHKey.MarshalJSON (types/ssh.go:49-54) writes an entry
// that has a path as `"id": path`, which is not a JSON value, so json.Marshal
// of the whole project fails. The entries are taken out of a copy of the
// services before encoding and put back as list items afterwards.
func composeProjectValueErr(p *ctypes.Project) (map[string]any, error) {
	if p == nil {
		return nil, nil
	}
	sshOf := map[string][]any{}
	enc := *p
	enc.Services = make(ctypes.Services, len(p.Services))
	for name, svc := range p.Services {
		if svc.Build != nil && len(svc.Build.SSH) > 0 {
			l := make([]any, 0, len(svc.Build.SSH))
			for _, k := range svc.Build.SSH {
				l = append(l, composeSSHEntry(k))
			}
			sshOf[name] = l
			b := *svc.Build
			b.SSH = nil
			svc.Build = &b
		}
		enc.Services[name] = svc
	}
	b, err := json.Marshal(enc)
	if err != nil {
		return nil, fmt.Errorf("encoding project %q: %w", p.Name, err)
	}
	var out map[string]any
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if err := d.Decode(&out); err != nil {
		return nil, fmt.Errorf("decoding project %q: %w", p.Name, err)
	}
	if services, ok := out["services"].(map[string]any); ok {
		for name, l := range sshOf {
			if svc, ok := services[name].(map[string]any); ok {
				if build, ok := svc["build"].(map[string]any); ok {
					build["ssh"] = l
				}
			}
		}
	}
	for _, key := range []string{"services", "jobs"} {
		if m, ok := out[key].(map[string]any); ok {
			for _, v := range m {
				if svc, ok := v.(map[string]any); ok {
					composeServiceFixups(svc)
				}
			}
		}
	}
	return out, nil
}

// composeServiceFixups rewrites compose-go JSON shapes to the contract's.
func composeServiceFixups(svc map[string]any) {
	// extra_hosts: compose-go writes a list of "host=ip" (or "host:ip");
	// the contract has map(list(string)) host -> addresses.
	if l, ok := svc["extra_hosts"].([]any); ok {
		m := map[string]any{}
		for _, e := range l {
			s, _ := e.(string)
			k, v, found := strings.Cut(s, "=")
			if !found {
				k, v, _ = strings.Cut(s, ":")
			}
			prev, _ := m[k].([]any)
			m[k] = append(prev, v)
		}
		svc["extra_hosts"] = m
	}
	// command / entrypoint may be a string in YAML; compose-go already
	// writes lists. tmpfs, dns, dns_search are StringOrList: lists.
	for _, k := range []string{"tmpfs", "dns", "dns_search"} {
		if s, ok := svc[k].(string); ok {
			svc[k] = []any{s}
		}
	}
	// expose items may be numbers.
	if l, ok := svc["expose"].([]any); ok {
		for i, e := range l {
			if n, ok := e.(json.Number); ok {
				l[i] = n.String()
			}
		}
	}
	// labels / annotations / sysctls / storage_opt as list "k=v" -> map.
	for _, k := range []string{"labels", "annotations", "sysctls", "storage_opt"} {
		if l, ok := svc[k].([]any); ok {
			m := map[string]any{}
			for _, e := range l {
				s, _ := e.(string)
				kk, v, _ := strings.Cut(s, "=")
				m[kk] = v
			}
			svc[k] = m
		}
	}
	// ulimits: compose-go's UlimitsConfig.MarshalJSON writes `single` as a bare
	// number (nofile: 1024) and {soft, hard} otherwise; the contract has the
	// struct shape {single, soft, hard} (tools/contractgen/composego.go).
	if m, ok := svc["ulimits"].(map[string]any); ok {
		for k, v := range m {
			if n, ok := v.(json.Number); ok {
				m[k] = map[string]any{"single": n}
			}
		}
	}
	// environment values may be null (variable without value).
	if m, ok := svc["environment"].(map[string]any); ok {
		for k, v := range m {
			if v == nil {
				delete(m, k)
			}
		}
	}
}

// composeSortedAny returns the sorted keys of a JSON object.
func composeSortedAny(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
