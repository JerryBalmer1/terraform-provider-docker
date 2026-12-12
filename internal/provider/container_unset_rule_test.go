package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/moby/moby/api/types/container"
)

// ctrUnsetPlan is a plan that leaves every engine-filled attribute null.
func ctrUnsetPlan() containerResourceModel {
	m := containerP2Model()
	m.Hostname, m.WorkingDir, m.StopSignal = types.StringNull(), types.StringNull(), types.StringNull()
	m.PidMode, m.UTSMode = types.StringNull(), types.StringNull()
	m.Tmpfs = types.MapNull(types.StringType)
	m.Annotations = types.MapNull(types.StringType)
	m.Ulimits = []containerUlimitModel{}
	m.Env = stringMapValue(map[string]string{"APP": "1"}, false)
	m.Healthcheck = &containerHealthcheckModel{
		Test: stringListValue([]string{"CMD", "true"}, false), Interval: durOf(types.StringValue("10s")),
		Timeout: durOf(types.StringNull()), StartPeriod: durOf(types.StringNull()), StartInterval: durOf(types.StringNull()),
		Retries: types.Int64Null(),
	}
	return m
}

func ctrUnsetInspect(t *testing.T, m containerResourceModel, podman bool) container.InspectResponse {
	t.Helper()
	var diags diag.Diagnostics
	cfg, hc, netCfg := containerBuildCreate(context.Background(), m, &diags)
	if diags.HasError() {
		t.Fatal(diags)
	}
	hc.Links = nil
	hc.Annotations = nil
	if podman {
		id := m.ID.ValueString()
		cfg.Hostname = id[:12]
		cfg.WorkingDir = "/"
		cfg.StopSignal = "SIGTERM"
		cfg.Env = append(cfg.Env, "HOME=/root", "HOSTNAME="+id[:12], "container=podman")
		cfg.Healthcheck.Timeout = 30e9
		cfg.Healthcheck.StartPeriod = 0
		hc.PidMode = "private"
		hc.UTSMode = "private"
		hc.Tmpfs = map[string]string{"/run": "rw,size=64m", "/tmp": "rw,noexec"}
		hc.Ulimits = []*container.Ulimit{{Name: "nofile", Soft: 1024, Hard: 4096}}
		hc.Annotations = map[string]string{"io.podman.annotations.init": "FALSE"}
	}
	return containerP2Inspect(m, cfg, hc, netCfg)
}

// TestContainerUnsetRulePodman: a Podman-shaped inspect that fills in values the
// configuration never set yields a state equal to the plan.
func TestContainerUnsetRulePodman(t *testing.T) {
	plan := ctrUnsetPlan()
	// Tmpfs set by the user keeps only the user's key.
	plan.Tmpfs = stringMapValue(map[string]string{"/run": "rw,size=64m"}, false)
	img := &container.Config{StopSignal: "SIGTERM"}

	got := containerFromInspect(ctrUnsetInspect(t, plan, true), img, plan)
	if !got.Tmpfs.Equal(plan.Tmpfs) {
		t.Errorf("tmpfs entries the config did not set must be dropped: %v", got.Tmpfs)
	}

	plan.Tmpfs = types.MapNull(types.StringType)
	got = containerFromInspect(ctrUnsetInspect(t, plan, true), img, plan)
	checks := map[string]bool{
		"hostname":             got.Hostname.IsNull(),
		"working_dir":          got.WorkingDir.IsNull(),
		"stop_signal":          got.StopSignal.IsNull(),
		"pid_mode":             got.PidMode.IsNull(),
		"uts_mode":             got.UTSMode.IsNull(),
		"tmpfs":                got.Tmpfs.IsNull(),
		"annotations":          got.Annotations.IsNull(),
		"ulimits":              len(got.Ulimits) == 0,
		"env":                  got.Env.Equal(plan.Env),
		"healthcheck.timeout":  got.Healthcheck != nil && got.Healthcheck.Timeout.IsNull(),
		"healthcheck.interval": got.Healthcheck != nil && got.Healthcheck.Interval.Equal(plan.Healthcheck.Interval),
		"healthcheck.test":     got.Healthcheck != nil && got.Healthcheck.Test.Equal(plan.Healthcheck.Test),
		"healthcheck.retries":  got.Healthcheck != nil && got.Healthcheck.Retries.IsNull(),
	}
	for k, ok := range checks {
		if !ok {
			t.Errorf("%s: engine-filled value leaked into state (got %+v)", k, got)
		}
	}

	// A configured attribute still mirrors the engine, so drift stays visible.
	plan.WorkingDir = types.StringValue("/srv")
	insp := ctrUnsetInspect(t, plan, true)
	insp.Config.WorkingDir = "/elsewhere"
	got = containerFromInspect(insp, img, plan)
	if got.WorkingDir.ValueString() != "/elsewhere" {
		t.Errorf("a configured working_dir must keep mirroring the engine: %v", got.WorkingDir)
	}
}

// TestContainerUnsetRuleDocker: a Docker-shaped inspect gives the same state with
// and without the rule; the rule changes nothing there.
func TestContainerUnsetRuleDocker(t *testing.T) {
	plan := ctrUnsetPlan()
	img := &container.Config{StopSignal: "SIGTERM"}
	insp := ctrUnsetInspect(t, plan, false)
	got := containerFromInspect(insp, img, plan)

	// The pre-rule result: the same function without the final pass.
	ctrUnsetRuleDisabled = true
	defer func() { ctrUnsetRuleDisabled = false }()
	want := containerFromInspect(insp, img, plan)
	if !ctrModelsEqual(t, got, want) {
		t.Error("rule changed a Docker-shaped read")
	}
}

func ctrModelsEqual(t *testing.T, a, b containerResourceModel) bool {
	t.Helper()
	sr := ctrSchema(t)
	var am, bm map[string]tftypes.Value
	if ctrState(t, sr, a).Raw.As(&am) != nil || ctrState(t, sr, b).Raw.As(&bm) != nil {
		t.Fatal("cannot read state")
	}
	same := true
	for k, v := range am {
		if !v.Equal(bm[k]) {
			t.Logf("attribute %s differs: %v vs %v", k, v, bm[k])
			same = false
		}
	}
	return same
}

// TestContainerUnsetRuleImport: with no prior state (import) the read is unchanged.
func TestContainerUnsetRuleImport(t *testing.T) {
	plan := ctrUnsetPlan()
	img := &container.Config{StopSignal: "SIGTERM"}
	insp := ctrUnsetInspect(t, plan, true)
	imp := containerResourceModel{
		ID: types.StringValue("web"), Image: types.StringNull(), Env: types.MapNull(types.StringType),
		Labels: types.MapNull(types.StringType), Command: types.ListNull(types.StringType), Entrypoint: types.ListNull(types.StringType),
		Memory: types.Int64Null(), CPUShares: types.Int64Null(), NanoCPUs: types.Int64Null(), MaximumRetryCount: types.Int64Null(),
		User: types.StringNull(), WorkingDir: types.StringNull(), Networks: types.MapNull(types.ObjectType{AttrTypes: ctrNetworkAttrTypes}),
		Wait: types.BoolNull(), WaitTimeout: durOf(types.StringNull()), Running: types.BoolNull(),
	}
	got := containerFromInspect(insp, img, imp)
	if got.WorkingDir.ValueString() != "/" {
		t.Errorf("import must report the engine's working_dir: %v", got.WorkingDir)
	}
	if got.Env.IsNull() || got.Env.Elements()["HOME"] == nil {
		t.Errorf("import must report env minus image defaults: %v", got.Env)
	}
}

// TestContainerUnsetRulePodmanNeedsRule proves the guard above has teeth: with
// the rule switched off, the same Podman-shaped inspect leaks engine-filled
// values into state, so the state differs from the plan.
func TestContainerUnsetRulePodmanNeedsRule(t *testing.T) {
	plan := ctrUnsetPlan()
	img := &container.Config{StopSignal: "SIGTERM"}
	insp := ctrUnsetInspect(t, plan, true)

	ctrUnsetRuleDisabled = true
	t.Cleanup(func() { ctrUnsetRuleDisabled = false })
	got := containerFromInspect(insp, img, plan)

	leaks := map[string]bool{
		"working_dir":         !got.WorkingDir.IsNull(),
		"uts_mode":            !got.UTSMode.IsNull(),
		"pid_mode":            !got.PidMode.IsNull(),
		"tmpfs":               !got.Tmpfs.IsNull(),
		"annotations":         !got.Annotations.IsNull(),
		"env":                 !got.Env.Equal(plan.Env),
		"healthcheck.timeout": got.Healthcheck != nil && !got.Healthcheck.Timeout.IsNull(),
	}
	for k, leaked := range leaks {
		if !leaked {
			t.Errorf("%s: expected the engine-filled value to leak with the rule off, but state equals the plan", k)
		}
	}
}
