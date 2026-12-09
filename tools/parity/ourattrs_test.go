package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/JerryBalmer1/terraform-provider-docker/tools/parity/paritydata"
)

func TestCheckOurAttrs(t *testing.T) {
	cur := []paritydata.Attr{
		{Type: "docker_volume", Path: "name", Kind: "string"},
		{Type: "docker_volume", Path: "labels", Kind: "map(string)"},
		{Type: "docker_container", Path: "healthcheck", Kind: "block"},
	}
	doc := RenamesDoc{Renames: []RenameRow{
		{Type: "docker_volume", KreuzwerkerAttr: strp("name"), OurAttr: strp("name")},
		{Type: "docker_container", KreuzwerkerAttr: strp("healthcheck"), OurAttr: strp("healthcheck")}, // a block
		{Type: "docker_volume", KreuzwerkerAttr: strp("driver_opts"), OurAttr: nil},                    // dropped
		{Type: "docker_volume", KreuzwerkerAttr: strp("labels.label"), OurAttr: strp("label_set")},     // renamed away
		{Type: "docker_network", KreuzwerkerAttr: strp("name"), OurAttr: strp("name")},                 // type gone
	}}
	got := CheckOurAttrs(cur, doc)
	if len(got) != 2 || got[0].Type != "docker_network" || got[1].Path != "label_set" || got[1].Kind != "stale" {
		t.Fatalf("problems = %+v", got)
	}
	if n := countOurAttrs(doc); n != 4 {
		t.Errorf("countOurAttrs = %d, want 4", n)
	}
}

func TestParseReferenceBlocks(t *testing.T) {
	dir := t.TempDir()
	page := "# docker_container\n\n## Arguments and attributes\n\n| `image` | `string` | x |\n\n" +
		"Nested blocks: `healthcheck` (single block, forces replacement), `ports` (list of blocks).\n\n" +
		"### `healthcheck`\n\n| `test` | `list(string)` | x |\n\nNested blocks: `inner` (set of blocks).\n"
	if err := os.WriteFile(filepath.Join(dir, "docker_container.md"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ParseReferenceBlocks(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"healthcheck": true, "ports": true, "healthcheck.inner": true}
	if len(got) != len(want) {
		t.Fatalf("blocks = %+v", got)
	}
	for _, a := range got {
		if a.Type != "docker_container" || a.Kind != "block" || !want[a.Path] {
			t.Errorf("unexpected block %+v", a)
		}
	}
}
