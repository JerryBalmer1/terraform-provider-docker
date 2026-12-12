package provider

// SELinux acceptance tests (SELinuxMatrix, build/selinuxmatrix.tasks.ps1): docker_container bind mounts with
// mounts.selinux_relabel against a Docker Engine on an SELinux-enforcing Rocky Linux 9 VM, reached over ssh://.
// They skip without TF_ACC, TF_ACC_SELINUX=1, an ssh:// DOCKER_HOST and TF_ACC_SELINUX_DIR (a directory on the VM,
// mode 0777, holding the subdirectories deny, private and shared, each with a file "f"; test/harness/selinux/ makes it).
// Only tfacc-selinux-* containers are created. Host paths are never labelled by the tests themselves: the daemon does it.

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const iSELinuxPrefix = "tfacc-selinux-"

// iSELinuxPreCheck skips unless the SELinux VM is configured, and returns the host directory on the VM.
func iSELinuxPreCheck(t *testing.T) string {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC not set; skipping acceptance test")
	}
	if os.Getenv("TF_ACC_SELINUX") != "1" {
		t.Skip("TF_ACC_SELINUX=1 not set; skipping the SELinux test (Invoke-Build SELinuxMatrix)")
	}
	if !strings.HasPrefix(os.Getenv("DOCKER_HOST"), "ssh://") {
		t.Skip("DOCKER_HOST is not an ssh:// host of the SELinux VM; skipping")
	}
	dir := os.Getenv("TF_ACC_SELINUX_DIR")
	if dir == "" {
		t.Skip("TF_ACC_SELINUX_DIR not set; skipping the SELinux test")
	}
	return strings.TrimRight(dir, "/")
}

// iSELinuxStep applies one config of exited one-shot containers and matches each container's logs.
func iSELinuxStep(t *testing.T, cfg string, checks ...resource.TestCheckFunc) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    []resource.TestStep{{Config: cfg, Check: resource.ComposeAggregateTestCheckFunc(checks...)}},
	})
}

func iSELinuxContainer(res, name, source, relabel, script, dependsOn string) string {
	rl := ""
	if relabel != "" {
		rl = fmt.Sprintf("    selinux_relabel = %q\n", relabel)
	}
	dep := ""
	if dependsOn != "" {
		dep = fmt.Sprintf("  depends_on = [%s]\n", dependsOn)
	}
	return fmt.Sprintf(`
resource "docker_container" %[1]q {
  name    = %[2]q
  image   = "busybox:1.36"
  command = ["sh", "-c", %[5]q]
  state   = "exited"
%[6]s  mounts {
    type   = "bind"
    source = %[3]q
    target = "/mnt/data"
%[4]s  }
}
`, res, name, source, rl, script, dep)
}

// TestAccSELinux_bindWithoutRelabelDenied: without selinux_relabel the container_t process cannot read the host directory.
func TestAccSELinux_bindWithoutRelabelDenied(t *testing.T) {
	dir := iSELinuxPreCheck(t)
	name := acctest.RandomWithPrefix(iSELinuxPrefix + "deny")
	iSELinuxStep(t,
		iSELinuxContainer("c", name, dir+"/deny", "",
			"if cat /mnt/data/f >/dev/null 2>&1; then echo ACCESS=ok; else echo ACCESS=denied; fi", ""),
		resource.TestMatchResourceAttr("docker_container.c", "logs", regexp.MustCompile(`ACCESS=denied`)))
}

// TestAccSELinux_bindRelabelZ: selinux_relabel "Z" relabels the directory privately; the container reads and writes it.
func TestAccSELinux_bindRelabelZ(t *testing.T) {
	dir := iSELinuxPreCheck(t)
	name := acctest.RandomWithPrefix(iSELinuxPrefix + "priv")
	iSELinuxStep(t,
		iSELinuxContainer("c", name, dir+"/private", "Z",
			"if cat /mnt/data/f >/dev/null 2>&1 && echo written > /mnt/data/w 2>/dev/null && cat /mnt/data/w; then echo ACCESS=rw; else echo ACCESS=denied; fi", ""),
		resource.TestMatchResourceAttr("docker_container.c", "logs", regexp.MustCompile(`ACCESS=rw`)))
}

// TestAccSELinux_bindRelabelzShared: selinux_relabel "z" gives a shared label, so a second container reads what the first wrote.
func TestAccSELinux_bindRelabelzShared(t *testing.T) {
	dir := iSELinuxPreCheck(t)
	n1 := acctest.RandomWithPrefix(iSELinuxPrefix + "z1")
	n2 := acctest.RandomWithPrefix(iSELinuxPrefix + "z2")
	cfg := iSELinuxContainer("a", n1, dir+"/shared", "z",
		"if echo from-a > /mnt/data/shared.txt 2>/dev/null; then echo WROTE=ok; else echo WROTE=denied; fi", "") +
		iSELinuxContainer("b", n2, dir+"/shared", "z",
			"if grep -q from-a /mnt/data/shared.txt 2>/dev/null; then echo SHARED=ok; else echo SHARED=denied; fi", "docker_container.a")
	iSELinuxStep(t, cfg,
		resource.TestMatchResourceAttr("docker_container.a", "logs", regexp.MustCompile(`WROTE=ok`)),
		resource.TestMatchResourceAttr("docker_container.b", "logs", regexp.MustCompile(`SHARED=ok`)))
}
