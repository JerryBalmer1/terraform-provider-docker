package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func under(path, root string) bool {
	if root == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// TestHermeticUnitEnvironment fails if a unit test can still see the real
// home directory or the host's Docker settings (see TestMain).
func TestHermeticUnitEnvironment(t *testing.T) {
	if os.Getenv("TF_ACC") != "" {
		t.Skip("acceptance run keeps the harness environment")
	}
	if realHomeDir == "" || hermeticDir == "" {
		t.Fatal("TestMain did not record the real home directory")
	}
	// The temp dir may itself sit under the real home on Windows, so the
	// check is "resolves inside the hermetic dir", never "not under home".
	if filepath.Clean(hermeticDir) == filepath.Clean(realHomeDir) {
		t.Fatalf("hermetic dir %q is the real home", hermeticDir)
	}
	home, err := os.UserHomeDir()
	if err != nil || !under(home, hermeticDir) {
		t.Errorf("os.UserHomeDir() = %q, %v: resolves outside the hermetic home %q (real home %q)", home, err, hermeticDir, realHomeDir)
	}
	dh, err := dockerHomeDir()
	if err != nil || !under(dh, hermeticDir) {
		t.Errorf("dockerHomeDir() = %q, %v: resolves outside the hermetic home %q (real home %q)", dh, err, hermeticDir, realHomeDir)
	}
	for _, k := range hermeticDirVars {
		if v := os.Getenv(k); v != hermeticDir {
			t.Errorf("%s = %q, want the hermetic dir %q", k, v, hermeticDir)
		}
	}
	for _, k := range hermeticUnsetVars {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s is set (%q) in a unit test", k, v)
		}
	}
	cfg := filepath.Join(dh, ".ssh", "config")
	if !under(cfg, hermeticDir) {
		t.Errorf("ssh config path %q is outside the hermetic home", cfg)
	}
	if _, err := os.Stat(cfg); err == nil {
		t.Errorf("ssh config %q exists in the hermetic home", cfg)
	}
}
