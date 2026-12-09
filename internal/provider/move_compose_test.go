package provider

import (
	"reflect"
	"testing"
)

// kwFixtureCompose is a kreuzwerker/docker v4.6.0 docker_compose state
// (a terraform-plugin-framework resource there, schema version 0).
const kwFixtureCompose = `{
  "config_paths": ["./compose.yaml", "./compose.prod.yaml"],
  "env_files": [".env.prod"],
  "id": "shop",
  "profiles": ["web"],
  "project_directory": "/srv/shop",
  "project_name": "shop",
  "remove_orphans": true,
  "wait": true,
  "wait_timeout": "2m"
}`

func TestMoveCompose(t *testing.T) {
	typ := tObj("id", tS, "name", tS, "files", tList(tS), "env_file", tList(tS), "profiles", tList(tS),
		"project_directory", tS, "wait", tB, "wait_timeout", tS, "remove_orphans", tB)
	got := kwValueGo(t, kwMoveCompose, typ, kwFixtureCompose)
	for k, w := range map[string]any{
		"id": "shop", "name": "shop", "files": []any{"./compose.yaml", "./compose.prod.yaml"}, "env_file": []any{".env.prod"},
		"profiles": []any{"web"}, "project_directory": "/srv/shop", "wait": true, "wait_timeout": "2m", "remove_orphans": true,
	} {
		kwExpect(t, got, typ, k, w)
	}
	// project_name unset: the id (the derived project name) is the name.
	got = kwValueGo(t, kwMoveCompose, typ, `{"config_paths":["c.yml"],"id":"derived","project_name":null}`)
	kwExpect(t, got, typ, "name", "derived")
	kwExpect(t, got, typ, "id", "derived")

	cur, ctyp, _ := kwMustMove(t, NewComposeResource(), "docker_compose", 0, kwFixtureCompose)
	kwExpect(t, cur, ctyp, "id", "shop")
	kwExpect(t, cur, ctyp, "files", []any{"./compose.yaml", "./compose.prod.yaml"})
	kwExpect(t, cur, ctyp, "env_file", []any{".env.prod"})
	kwExpect(t, cur, ctyp, "wait_timeout", "2m")
}

// kwFixtureCompose47 is a kreuzwerker/docker v4.7.0 docker_compose state: the 4.6.0 attributes plus content_hash
// (new in v4.7.0, #1003: SHA-256 of the files listed in config_paths). The schema version is still 0.
const kwFixtureCompose47 = `{
  "config_paths": ["./compose.yaml", "./compose.prod.yaml"],
  "content_hash": "3f1c5b0c9a4e2d7b6a8f0e1d2c3b4a5968778695a4b3c2d1e0f9a8b7c6d5e4f",
  "env_files": [".env.prod"],
  "id": "shop",
  "profiles": ["web"],
  "project_directory": "/srv/shop",
  "project_name": "shop",
  "remove_orphans": true,
  "wait": true,
  "wait_timeout": "2m"
}`

// TestMoveCompose_kreuzwerker47: a v4.7.0 state with content_hash moves cleanly and to the same state as the v4.6.0
// fixture without it; content_hash maps to nothing (reference/_gen/renames.json: dropped, our spec_hash is computed at
// plan time). The 4.6.0 fixtures stay as they are.
func TestMoveCompose_kreuzwerker47(t *testing.T) {
	old, ctyp, _ := kwMustMove(t, NewComposeResource(), "docker_compose", 0, kwFixtureCompose)
	cur, _, _ := kwMustMove(t, NewComposeResource(), "docker_compose", 0, kwFixtureCompose47)
	if _, ok := cur["content_hash"]; ok {
		t.Error("content_hash leaked into the moved state")
	}
	for k, w := range old {
		if got := cur[k]; !reflect.DeepEqual(got, w) {
			t.Errorf("attribute %s: v4.7.0 state moved to %v, v4.6.0 state moved to %v", k, got, w)
		}
	}
	for k, w := range map[string]any{
		"id": "shop", "name": "shop", "files": []any{"./compose.yaml", "./compose.prod.yaml"}, "env_file": []any{".env.prod"},
		"profiles": []any{"web"}, "project_directory": "/srv/shop", "wait": true, "wait_timeout": "2m", "remove_orphans": true,
	} {
		kwExpect(t, cur, ctyp, k, w)
	}
	// mode is "local": kreuzwerker deploys locally only, and a null mode would plan a replacement (mode forces it).
	if cur["mode"] != composeModeLocal {
		t.Errorf("mode = %v after the move, want %q", cur["mode"], composeModeLocal)
	}
	// spec_hash is ours and computed: the move leaves it unset so the first plan computes it.
	if v := cur["spec_hash"]; v != nil {
		t.Errorf("spec_hash = %v after the move, want null", v)
	}
}
