package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// base is the "released" schema every case starts from.
func base() *Doc {
	return &Doc{Kinds: map[string]map[string]*Block{
		"resource": {"docker_x": {
			Attributes: map[string]*Attr{
				"id":     {Type: "tftypes.String", Computed: true},
				"name":   {Type: "tftypes.String", Optional: true, Computed: true},
				"must":   {Type: "tftypes.String", Required: true},
				"secret": {Type: "tftypes.String", Optional: true, Sensitive: true},
				"wo":     {Type: "tftypes.String", Optional: true, WriteOnly: true},
				"opts": {Type: "tftypes.Object", Optional: true, Nested: &Block{Nesting: "SINGLE",
					Attributes: map[string]*Attr{"a": {Type: "tftypes.String", Optional: true}}}},
			},
			Blocks: map[string]*Block{
				"port": {Nesting: "LIST", Attributes: map[string]*Attr{"internal": {Type: "tftypes.Number", Required: true}}},
			},
		}},
		"data_source":        {"docker_d": {Attributes: map[string]*Attr{"id": {Type: "tftypes.String", Computed: true}}}},
		"action":             {"docker_a": {}},
		"function":           {"f": {Attributes: map[string]*Attr{"param00:x": {Type: "tftypes.String", Required: true}}}},
		"ephemeral_resource": {"docker_e": {}},
		"list_resource":      {"docker_l": {}},
	}}
}

func ids(bs []Break) string {
	var s []string
	for _, b := range bs {
		s = append(s, b.ID)
	}
	return strings.Join(s, ",")
}

func TestCompareIdentical(t *testing.T) {
	if b := Compare(base(), base()); len(b) != 0 {
		t.Fatalf("unexpected breaks: %v", ids(b))
	}
}

func TestCompareBreakKinds(t *testing.T) {
	res := func(d *Doc) *Block { return d.Kinds["resource"]["docker_x"] }
	cases := []struct {
		name string
		edit func(d *Doc)
		want string
	}{
		{"removed resource", func(d *Doc) { delete(d.Kinds["resource"], "docker_x") }, "resource.docker_x:removed"},
		{"removed data source", func(d *Doc) { delete(d.Kinds["data_source"], "docker_d") }, "data_source.docker_d:removed"},
		{"removed action", func(d *Doc) { delete(d.Kinds["action"], "docker_a") }, "action.docker_a:removed"},
		{"removed function", func(d *Doc) { delete(d.Kinds["function"], "f") }, "function.f:removed"},
		{"removed ephemeral", func(d *Doc) { delete(d.Kinds["ephemeral_resource"], "docker_e") }, "ephemeral_resource.docker_e:removed"},
		{"removed list resource", func(d *Doc) { delete(d.Kinds["list_resource"], "docker_l") }, "list_resource.docker_l:removed"},
		{"removed attribute", func(d *Doc) { delete(res(d).Attributes, "name") }, "resource.docker_x.name:removed"},
		{"removed nested attribute", func(d *Doc) { delete(res(d).Attributes["opts"].Nested.Attributes, "a") }, "resource.docker_x.opts.a:removed"},
		{"removed block attribute", func(d *Doc) { delete(res(d).Blocks["port"].Attributes, "internal") }, "resource.docker_x.port.internal:removed"},
		{"removed block", func(d *Doc) { delete(res(d).Blocks, "port") }, "resource.docker_x.port:removed"},
		{"type changed", func(d *Doc) { res(d).Attributes["name"].Type = "tftypes.Number" }, "resource.docker_x.name:type-changed"},
		{"block attribute type changed", func(d *Doc) { res(d).Blocks["port"].Attributes["internal"].Type = "tftypes.String" }, "resource.docker_x.port.internal:type-changed"},
		{"block nesting changed", func(d *Doc) { res(d).Blocks["port"].Nesting = "SET" }, "resource.docker_x.port:type-changed"},
		{"plain to nested", func(d *Doc) { res(d).Attributes["name"].Nested = &Block{} }, "resource.docker_x.name:type-changed"},
		{"function param type", func(d *Doc) { d.Kinds["function"]["f"].Attributes["param00:x"].Type = "tftypes.Number" }, "function.f.param00:x:type-changed"},
		{"optional to required", func(d *Doc) { a := res(d).Attributes["name"]; a.Required, a.Optional = true, false }, "resource.docker_x.name:optional-to-required"},
		{"optional removed", func(d *Doc) { res(d).Attributes["name"].Optional = false }, "resource.docker_x.name:optional-removed"},
		{"computed removed", func(d *Doc) { res(d).Attributes["id"].Computed = false }, "resource.docker_x.id:computed-removed"},
		{"write-only removed", func(d *Doc) { res(d).Attributes["wo"].WriteOnly = false }, "resource.docker_x.wo:write-only-removed"},
		{"sensitive removed", func(d *Doc) { res(d).Attributes["secret"].Sensitive = false }, "resource.docker_x.secret:sensitive-removed"},
		{"new required attribute", func(d *Doc) { res(d).Attributes["fresh"] = &Attr{Type: "tftypes.String", Required: true} }, "resource.docker_x.fresh:new-required"},
		{"new required in existing block", func(d *Doc) {
			res(d).Blocks["port"].Attributes["proto"] = &Attr{Type: "tftypes.String", Required: true}
		}, "resource.docker_x.port.proto:new-required"},
		{"new required in existing nested attribute", func(d *Doc) {
			res(d).Attributes["opts"].Nested.Attributes["b"] = &Attr{Type: "tftypes.String", Required: true}
		}, "resource.docker_x.opts.b:new-required"},
		{"new required in new block", func(d *Doc) {
			res(d).Blocks["healthcheck"] = &Block{Nesting: "LIST", Attributes: map[string]*Attr{"test": {Type: "tftypes.String", Required: true}}}
		}, "resource.docker_x.healthcheck.test:new-required"},
		{"new required block", func(d *Doc) { res(d).Blocks["healthcheck"] = &Block{Nesting: "LIST", MinItems: 1} }, "resource.docker_x.healthcheck:new-required"},
		{"min items raised", func(d *Doc) { res(d).Blocks["port"].MinItems = 1 }, "resource.docker_x.port:new-required"},
		{"max items lowered", func(d *Doc) { res(d).Blocks["port"].MaxItems = 1 }, "resource.docker_x.port:max-items-decreased"},
		{"removed function parameter", func(d *Doc) { delete(d.Kinds["function"]["f"].Attributes, "param00:x") }, "function.f.param00:x:removed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := base()
			c.edit(n)
			if got := ids(Compare(base(), n)); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestCompareAdditionsPass(t *testing.T) {
	n := base()
	r := n.Kinds["resource"]["docker_x"]
	r.Attributes["extra_opt"] = &Attr{Type: "tftypes.String", Optional: true}
	r.Attributes["extra_computed"] = &Attr{Type: "tftypes.String", Computed: true}
	r.Attributes["id"].Sensitive = true   // gaining sensitive is fine
	r.Attributes["name"].Required = false // unchanged flags
	r.Attributes["must"].Optional = true  // required -> optional is relaxing
	r.Attributes["must"].Required = false
	r.Blocks["port"].Attributes["proto"] = &Attr{Type: "tftypes.String", Optional: true}
	r.Blocks["new_block"] = &Block{Nesting: "LIST", Attributes: map[string]*Attr{"x": {Type: "tftypes.String", Optional: true}}}
	n.Kinds["resource"]["docker_new"] = &Block{Attributes: map[string]*Attr{"req": {Type: "tftypes.String", Required: true}}, Blocks: map[string]*Block{"b": {MinItems: 1}}}
	n.Kinds["data_source"]["docker_newd"] = &Block{}
	n.Kinds["action"]["docker_newa"] = &Block{}
	n.Kinds["function"]["g"] = &Block{}
	if b := Compare(base(), n); len(b) != 0 {
		t.Fatalf("additions must pass, got %v", ids(b))
	}
}

func TestEvaluateAccepted(t *testing.T) {
	n := base()
	delete(n.Kinds["resource"]["docker_x"].Attributes, "name")
	breaks := Compare(base(), n)

	if v := Evaluate(breaks, nil); v.OK() || len(v.Breaks) != 1 {
		t.Fatalf("an unaccepted break must fail: %+v", v)
	}
	acc := []Accepted{{ID: "resource.docker_x.name:removed", Reason: "renamed to label in 1.0"}}
	v := Evaluate(breaks, acc)
	if !v.OK() || len(v.Accepted) != 1 || v.Accepted[0].Reason == "" {
		t.Fatalf("an accepted break with a reason must pass and be listed: %+v", v)
	}
	for _, reason := range []string{"", "   "} {
		v := Evaluate(breaks, []Accepted{{ID: "resource.docker_x.name:removed", Reason: reason}})
		if v.OK() || len(v.Invalid) != 1 || len(v.Breaks) != 1 {
			t.Fatalf("a reasonless accepted break must fail (reason %q): %+v", reason, v)
		}
	}
	// A reasonless entry fails even when it matches nothing.
	if v := Evaluate(nil, []Accepted{{ID: "resource.nothing:removed"}}); v.OK() {
		t.Fatalf("reasonless entry must fail: %+v", v)
	}
	// A stale entry (matches no break) is reported and does not fail.
	v = Evaluate(nil, acc)
	if !v.OK() || len(v.Stale) != 1 {
		t.Fatalf("stale entry: %+v", v)
	}
}

func TestLoadAccepted(t *testing.T) {
	dir := t.TempDir()
	if a, err := LoadAccepted(filepath.Join(dir, "none.json")); err != nil || a != nil {
		t.Fatalf("missing file is an empty list: %v %v", a, err)
	}
	p := filepath.Join(dir, "a.json")
	os.WriteFile(p, []byte(`[{"id":"resource.x:removed","reason":"why"}]`), 0o644)
	a, err := LoadAccepted(p)
	if err != nil || len(a) != 1 || a[0].Reason != "why" {
		t.Fatalf("load: %v %v", a, err)
	}
	os.WriteFile(p, []byte(`{`), 0o644)
	if _, err := LoadAccepted(p); err == nil {
		t.Fatal("bad JSON must error")
	}
}

func TestNewestSchema(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"v0.3.0.json", "v0.10.0.json", "v0.9.9.json", "v1.0.0-rc.1.json", "accepted-breaks.json", "notes.md"} {
		os.WriteFile(filepath.Join(dir, n), []byte("{}"), 0o644)
	}
	if got, err := NewestSchema(dir); err != nil || got != "v1.0.0-rc.1.json" {
		t.Fatalf("got %q %v", got, err)
	}
	os.WriteFile(filepath.Join(dir, "v1.0.0.json"), []byte("{}"), 0o644)
	if got, _ := NewestSchema(dir); got != "v1.0.0.json" {
		t.Fatalf("a release outranks its prerelease: %q", got)
	}
	if _, err := NewestSchema(t.TempDir()); err == nil {
		t.Fatal("empty dir must error")
	}
}

// TestDumpInProcess dumps the real provider and requires a sane, deterministic result.
func TestDumpInProcess(t *testing.T) {
	a, err := Dump(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Dump(t.Context(), "test")
	if counts(a) != counts(b) {
		t.Fatal("dump is not deterministic")
	}
	if len(a.Kinds["resource"]) == 0 || len(a.Kinds["function"]) == 0 || len(a.Kinds["action"]) == 0 {
		t.Fatalf("empty dump: %s", counts(a))
	}
	if bs := Compare(a, b); len(bs) != 0 {
		t.Fatalf("a schema must be compatible with itself: %v", ids(bs))
	}
}
