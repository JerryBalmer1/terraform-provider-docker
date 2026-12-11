package provider

import (
	"runtime"
	"testing"
)

func TestDefaultDockerHostFor(t *testing.T) {
	cases := map[string]string{
		"windows": "npipe:////./pipe/docker_engine",
		"linux":   "unix:///var/run/docker.sock",
		"darwin":  "unix:///var/run/docker.sock",
		"freebsd": "unix:///var/run/docker.sock",
	}
	for goos, want := range cases {
		if got := defaultDockerHostFor(goos); got != want {
			t.Errorf("defaultDockerHostFor(%q) = %q, want %q", goos, got, want)
		}
	}
	if defaultDockerHost != defaultDockerHostFor(runtime.GOOS) {
		t.Errorf("defaultDockerHost = %q, not the default for %s", defaultDockerHost, runtime.GOOS)
	}
}
