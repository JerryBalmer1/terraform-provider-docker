package provider

// Unit tests for kreuzwerker v2 Feat changelog cases (reference/verification/kreuzwerker-changelog-cases.csv).

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/moby/moby/api/types/mount"
)

// TestCasesV2Feat_privilegedExpand covers v2.8.0-add-privileged-option-to-docker-containe and
// v2.8.0-add-privileged-option-to-docker-containe-2: privileged = true reaches HostConfig.Privileged (and false does
// not). The daemon-side inspect is TestAccCasesV2Feat_privileged.
func TestCasesV2Feat_privilegedExpand(t *testing.T) {
	for _, want := range []bool{true, false} {
		m := containerP2Model()
		m.Privileged = types.BoolValue(want)
		var diags diag.Diagnostics
		_, hc, _ := containerBuildCreate(context.Background(), m, &diags)
		if diags.HasError() {
			t.Fatal(diags)
		}
		if hc.Privileged != want {
			t.Errorf("privileged = %v: HostConfig.Privileged = %v", want, hc.Privileged)
		}
	}
}

// TestCasesV2Feat_workingDirExpand covers v2.8.0-181: working_dir lands in Config.WorkingDir.
func TestCasesV2Feat_workingDirExpand(t *testing.T) {
	m := containerP2Model()
	m.WorkingDir = types.StringValue("/tmp")
	var diags diag.Diagnostics
	cfg, _, _ := containerBuildCreate(context.Background(), m, &diags)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if cfg.WorkingDir != "/tmp" {
		t.Errorf("Config.WorkingDir = %q, want /tmp", cfg.WorkingDir)
	}
}

// TestCasesV2Feat_awslogsDriver covers v2.8.0-28: logging driver awslogs with its options is passed through to
// HostConfig.LogConfig unchanged (the driver is a free string).
func TestCasesV2Feat_awslogsDriver(t *testing.T) {
	m := containerP2Model()
	m.Logging = &ctrLoggingModel{Driver: types.StringValue("awslogs"),
		Options: stringMapValue(map[string]string{"awslogs-region": "eu-west-1", "awslogs-group": "g"}, false)}
	var diags diag.Diagnostics
	_, hc, _ := containerBuildCreate(context.Background(), m, &diags)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if hc.LogConfig.Type != "awslogs" || hc.LogConfig.Config["awslogs-region"] != "eu-west-1" || hc.LogConfig.Config["awslogs-group"] != "g" {
		t.Errorf("LogConfig = %+v", hc.LogConfig)
	}
}

// TestCasesV2Feat_windowsMountPaths covers v2.8.0-13584: mounts with Windows-style target and bind source are
// accepted (no path-shape rule) and expand verbatim into HostConfig.Mounts; a plan with them succeeds.
func TestCasesV2Feat_windowsMountPaths(t *testing.T) {
	out, err := containerExpandMounts([]containerMountModel{
		{Type: types.StringValue("bind"), Source: types.StringValue(`C:\host`), Target: types.StringValue(`C:\data`), ReadOnly: types.BoolValue(false)},
		{Type: types.StringValue("volume"), Source: types.StringValue("vol1"), Target: types.StringValue(`D:\vol`), ReadOnly: types.BoolValue(false)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].Type != mount.TypeBind || out[0].Source != `C:\host` || out[0].Target != `C:\data` || out[1].Target != `D:\vol` {
		t.Errorf("mounts = %+v", out)
	}

	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
			Config: `
resource "docker_container" "c" {
  name  = "cv2e-win"
  image = "mcr.microsoft.com/windows/nanoserver:ltsc2022"
  mounts {
    type   = "bind"
    source = "C:\\host"
    target = "C:\\data"
  }
}
`,
		}},
	})
}
