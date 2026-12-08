package provider

import (
	"reflect"
	"testing"
)

// TestComposeProjectValueBuildSSH: a build.ssh entry with a path no longer empties the structured project
// (compose-go writes such an entry as the invalid JSON `"id": path`); entries come out in the compose-spec
// list form and the project's other fields are kept.
func TestComposeProjectValueBuildSSH(t *testing.T) {
	d := composeMustLoad(t, composeInputs{Content: `name: sshp
services:
  app:
    image: busybox:1.36
    build:
      context: .
      ssh:
        default: /home/me/.ssh/id_ed25519
        agent:
  other:
    image: alpine:3.20
`, WorkingDir: t.TempDir()})
	v, err := composeProjectValueErr(d.Project)
	if err != nil {
		t.Fatal(err)
	}
	services, _ := v["services"].(map[string]any)
	if len(services) != 2 || v["name"] != "sshp" {
		t.Fatalf("project %v", v)
	}
	app, _ := services["app"].(map[string]any)
	build, _ := app["build"].(map[string]any)
	got, _ := build["ssh"].([]any)
	if len(got) != 2 {
		t.Fatalf("build %v", build)
	}
	set := map[any]bool{got[0]: true, got[1]: true}
	if !set["default=/home/me/.ssh/id_ed25519"] || !set["agent"] {
		t.Errorf("ssh entries %v", got)
	}
	if app["image"] != "busybox:1.36" || build["context"] == nil {
		t.Errorf("app %v", app)
	}
	if !reflect.DeepEqual(composeProjectValue(d.Project)["name"], "sshp") {
		t.Error("composeProjectValue must agree")
	}
	// The source project is unchanged.
	if n := len(d.Project.Services["app"].Build.SSH); n != 2 {
		t.Errorf("source project's ssh entries: %d", n)
	}
}
