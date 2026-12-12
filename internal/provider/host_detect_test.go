package provider

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

const (
	tRootlessDocker = "unix:///run/user/1000/docker.sock"
	tRootlessPodman = "unix:///run/user/1000/podman/podman.sock"
	tSysDocker      = "unix:///var/run/docker.sock"
	tSysPodman      = "unix:///run/podman/podman.sock"
)

func fakeEnv(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func fakeProbe(hosts ...string) (func(string) bool, *[]string) {
	set := map[string]bool{}
	for _, h := range hosts {
		set[h] = true
	}
	var asked []string
	return func(h string) bool { asked = append(asked, h); return set[h] }, &asked
}

func TestDetectDockerHostLinux(t *testing.T) {
	xdg := fakeEnv(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"})
	cases := []struct {
		name     string
		env      func(string) string
		answer   []string
		want     string
		wantRule string
		wantAll  []string
	}{
		{"rootless docker alone", xdg, []string{tRootlessDocker}, tRootlessDocker, "rootless Docker socket $XDG_RUNTIME_DIR/docker.sock", []string{tRootlessDocker}},
		{"rootless podman alone", xdg, []string{tRootlessPodman}, tRootlessPodman, "rootless Podman socket $XDG_RUNTIME_DIR/podman/podman.sock", []string{tRootlessPodman}},
		{"system docker alone", xdg, []string{tSysDocker}, tSysDocker, "system Docker socket /var/run/docker.sock", []string{tSysDocker}},
		{"system podman alone", xdg, []string{tSysPodman}, tSysPodman, "system Podman socket /run/podman/podman.sock", []string{tSysPodman}},
		{"all answer: rootless docker wins", xdg, []string{tSysPodman, tSysDocker, tRootlessPodman, tRootlessDocker}, tRootlessDocker, "rootless Docker", []string{tRootlessDocker, tRootlessPodman, tSysDocker, tSysPodman}},
		{"rootless podman beats system", xdg, []string{tSysPodman, tSysDocker, tRootlessPodman}, tRootlessPodman, "rootless Podman", []string{tRootlessPodman, tSysDocker, tSysPodman}},
		{"system docker beats system podman", xdg, []string{tSysPodman, tSysDocker}, tSysDocker, "system Docker", []string{tSysDocker, tSysPodman}},
		{"XDG_RUNTIME_DIR unset skips rootless", fakeEnv(nil), []string{tRootlessDocker, tSysPodman}, tSysPodman, "system Podman", []string{tSysPodman}},
		{"nothing answers", xdg, nil, "unix:///var/run/docker.sock", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			probe, _ := fakeProbe(tc.answer...)
			for _, goos := range []string{"linux", "darwin"} {
				host, rule, all := detectDockerHost(goos, tc.env, probe)
				if host != tc.want || !strings.Contains(rule, tc.wantRule) || !reflect.DeepEqual(all, tc.wantAll) {
					t.Errorf("%s: got %q %q %v, want %q %q %v", goos, host, rule, all, tc.want, tc.wantRule, tc.wantAll)
				}
			}
		})
	}
}

func TestDetectDockerHostNeverProbesRootlessWithoutXDG(t *testing.T) {
	probe, asked := fakeProbe()
	detectDockerHost("linux", fakeEnv(nil), probe)
	if !reflect.DeepEqual(*asked, []string{tSysDocker, tSysPodman}) {
		t.Errorf("probed %v", *asked)
	}
}

func TestDetectDockerHostWindows(t *testing.T) {
	cases := []struct {
		answer  []string
		want    string
		rule    string
		wantAll []string
	}{
		{[]string{hostDockerDesktopPipe}, hostDockerDesktopPipe, "Docker Desktop", []string{hostDockerDesktopPipe}},
		{[]string{hostPodmanWindowsPipe}, hostPodmanWindowsPipe, "Podman machine", []string{hostPodmanWindowsPipe}},
		{[]string{hostPodmanWindowsPipe, hostDockerDesktopPipe}, hostDockerDesktopPipe, "Docker Desktop", []string{hostDockerDesktopPipe, hostPodmanWindowsPipe}},
		{nil, hostDockerDesktopPipe, "", nil},
	}
	for _, tc := range cases {
		// XDG_RUNTIME_DIR must not matter on Windows.
		probe, _ := fakeProbe(tc.answer...)
		host, rule, all := detectDockerHost("windows", fakeEnv(map[string]string{"XDG_RUNTIME_DIR": "/x"}), probe)
		if host != tc.want || !strings.Contains(rule, tc.rule) || !reflect.DeepEqual(all, tc.wantAll) {
			t.Errorf("%v: got %q %q %v", tc.answer, host, rule, all)
		}
	}
}

func TestApplyDetectedHost(t *testing.T) {
	env := fakeEnv(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"})
	t.Run("one answers: no warning", func(t *testing.T) {
		ep := endpointConfig{Host: defaultDockerHost, HostSource: hostSourceDefault}
		probe, _ := fakeProbe(tRootlessDocker)
		var d diag.Diagnostics
		applyDetectedHost(context.Background(), &ep, "linux", env, probe, &d)
		if ep.Host != tRootlessDocker || !strings.Contains(ep.HostSource, "rootless Docker") || len(d) != 0 {
			t.Errorf("%+v %v", ep, d)
		}
	})
	t.Run("two answer: exactly one warning", func(t *testing.T) {
		ep := endpointConfig{Host: defaultDockerHost, HostSource: hostSourceDefault}
		probe, _ := fakeProbe(tRootlessDocker, tSysDocker, tSysPodman)
		var d diag.Diagnostics
		applyDetectedHost(context.Background(), &ep, "linux", env, probe, &d)
		if len(d) != 1 || d[0].Severity() != diag.SeverityWarning || d.HasError() {
			t.Fatalf("diags %v", d)
		}
		det := d[0].Detail()
		if !strings.Contains(det, tRootlessDocker) || !strings.Contains(det, tSysDocker) || !strings.Contains(det, "`host`") {
			t.Errorf("detail %q", det)
		}
		if len(ep.HostCandidates) != 3 {
			t.Errorf("candidates %v", ep.HostCandidates)
		}
	})
	t.Run("none answers: default kept", func(t *testing.T) {
		ep := endpointConfig{Host: defaultDockerHost, HostSource: hostSourceDefault}
		probe, _ := fakeProbe()
		var d diag.Diagnostics
		applyDetectedHost(context.Background(), &ep, "linux", env, probe, &d)
		if ep.Host != defaultDockerHost || ep.HostSource != hostSourceDefault || len(d) != 0 {
			t.Errorf("%+v %v", ep, d)
		}
	})
	t.Run("configured host: never probes", func(t *testing.T) {
		for _, src := range []string{hostSourceArgument, hostSourceEnv, hostSourceSSHBlock, `Docker context "x" (named by y)`} {
			ep := endpointConfig{Host: "tcp://h:2375", HostSource: src}
			probe, asked := fakeProbe(tSysDocker)
			var d diag.Diagnostics
			applyDetectedHost(context.Background(), &ep, "linux", env, probe, &d)
			if len(*asked) != 0 || ep.Host != "tcp://h:2375" {
				t.Errorf("%s: probed %v host %q", src, *asked, ep.Host)
			}
		}
	})
}

func TestVersionDataSourceHostAttributes(t *testing.T) {
	_, pd := objFake(t)
	pd.Endpoint.Host = tRootlessDocker
	pd.Endpoint.HostSource = hostSourceDetected("rootless Docker socket $XDG_RUNTIME_DIR/docker.sock")
	st, d := objReadDS(t, NewVersionDataSource(), pd, nil)
	if d.HasError() {
		t.Fatal(d)
	}
	if objAttr(t, st, "engine_host") != tRootlessDocker || !strings.Contains(objAttr(t, st, "engine_host_source"), "rootless Docker socket") {
		t.Errorf("host %q source %q", objAttr(t, st, "engine_host"), objAttr(t, st, "engine_host_source"))
	}
}
