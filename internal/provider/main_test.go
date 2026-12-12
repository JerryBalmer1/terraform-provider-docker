package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// realHomeDir records the developer's real home
// before TestMain overrides it, so the guard in hermetic_env_test.go can prove
// no unit test resolves under it.
var (
	realHomeDir string
	hermeticDir string
)

// hermeticUnsetVars are host Docker settings that must not leak into unit
// tests. They are unset (not pointed at a directory): DOCKER_HOST and
// DOCKER_CONTEXT select an endpoint, DOCKER_TLS_VERIFY / DOCKER_CERT_PATH
// would switch on TLS with host certificates.
var hermeticUnsetVars = []string{"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"}

// hermeticDirVars are pointed at an empty temp directory. HOMEDRIVE and
// HOMEPATH are not consulted by os.UserHomeDir (HOME on Unix, USERPROFILE on
// Windows), which is what dockerHomeDir resolves through, so they stay as is.
var hermeticDirVars = []string{"HOME", "USERPROFILE", "XDG_RUNTIME_DIR", "DOCKER_CONFIG"}

// TestMain keeps unit tests off the developer's real ~/.ssh/config,
// ~/.docker and Docker environment. Acceptance runs (TF_ACC set) keep the
// environment the harness gives them.
func TestMain(m *testing.M) {
	if os.Getenv("TF_ACC") != "" {
		os.Exit(m.Run())
	}
	realHomeDir, _ = os.UserHomeDir()
	dir, err := os.MkdirTemp("", "tpd-unit-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		os.Exit(1)
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	hermeticDir = dir
	for _, k := range hermeticDirVars {
		os.Setenv(k, dir)
	}
	for _, k := range hermeticUnsetVars {
		os.Unsetenv(k)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
