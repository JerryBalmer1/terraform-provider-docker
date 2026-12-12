// Command schemadump dumps and compares provider schemas.
//
//	schemadump -dump -out reference/schema/v0.3.0.json [-version 0.3.0]   normalized schema of this source tree
//	schemadump -compat [-dir reference/schema] [-accepted reference/schema/accepted-breaks.json]
//
// -compat dumps the working tree and compares it with the newest vX.Y.Z.json in -dir (SchemaCompat). It exits 1 on a
// breaking change that is not in the accepted list. accepted-breaks.json is a JSON array of
// {"id": "<kind>.<name>[.<attr path>]:<break kind>", "reason": "<why>"}, for example
// {"id": "resource.docker_container.old_arg:removed", "reason": "renamed to new_arg in 1.0, see the migration guide"}.
// The reason is required; an entry without one fails the check. Break kinds: removed, type-changed,
// optional-to-required, optional-removed, new-required, computed-removed, write-only-removed, sensitive-removed,
// max-items-decreased. Kinds: provider, resource, data_source, ephemeral_resource, action, list_resource,
// resource_identity, function.
//
// The dump code uses only provider.New and the public protocol types, so it dumps any release when copied into its
// tree (that is how the saved schemas are made).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	dump := flag.Bool("dump", false, "dump this tree's schema")
	compat := flag.Bool("compat", false, "compare this tree's schema with the newest saved release")
	out := flag.String("out", "", "with -dump: output file (default stdout)")
	ver := flag.String("version", "dev", "with -dump: version recorded in the file")
	dir := flag.String("dir", "reference/schema", "with -compat: directory of saved schemas")
	accepted := flag.String("accepted", "", "with -compat: accepted breaks file (default <dir>/accepted-breaks.json)")
	flag.Parse()
	switch {
	case *dump:
		doc, err := Dump(context.Background(), *ver)
		check(err)
		b, err := json.MarshalIndent(doc, "", "  ")
		check(err)
		b = append(b, '\n')
		if *out == "" {
			os.Stdout.Write(b)
			return
		}
		check(os.WriteFile(*out, b, 0o644))
		fmt.Printf("schemadump: wrote %s (%s)\n", *out, counts(doc))
	case *compat:
		os.Exit(runCompat(*dir, *accepted))
	default:
		flag.Usage()
		os.Exit(2)
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "schemadump:", err)
		os.Exit(2)
	}
}

func runCompat(dir, acceptedPath string) int {
	name, err := NewestSchema(dir)
	check(err)
	b, err := os.ReadFile(filepath.Join(dir, name))
	check(err)
	var old Doc
	check(json.Unmarshal(b, &old))
	cur, err := Dump(context.Background(), "dev")
	check(err)
	if acceptedPath == "" {
		acceptedPath = filepath.Join(dir, "accepted-breaks.json")
	}
	acc, err := LoadAccepted(acceptedPath)
	check(err)
	v := Evaluate(Compare(&old, cur), acc)
	fmt.Printf("SchemaCompat: saved %s (%s)\n", name, counts(&old))
	fmt.Printf("SchemaCompat: working tree (%s)\n", counts(cur))
	fmt.Printf("SchemaCompat: %d accepted break(s) listed in %s\n", len(acc), acceptedPath)
	for _, a := range v.Accepted {
		fmt.Printf("ACCEPTED BREAK %s: %s\n", a.ID, a.Reason)
	}
	for _, a := range v.Stale {
		fmt.Printf("NOTE accepted break %s matches no break any more (remove it once the next release schema is saved): %s\n", a.ID, a.Reason)
	}
	for _, a := range v.Invalid {
		fmt.Printf("INVALID accepted break %q: id and a non-blank reason are required\n", a.ID)
	}
	for _, br := range v.Breaks {
		fmt.Printf("BREAK %s: %s\n", br.ID, br.Msg)
	}
	if v.OK() {
		fmt.Printf("SchemaCompat: compatible with %s (%d accepted break(s))\n", name, len(v.Accepted))
		return 0
	}
	fmt.Printf("SchemaCompat: FAIL, %d unaccepted break(s), %d invalid accepted entr(ies) against %s\n", len(v.Breaks), len(v.Invalid), name)
	return 1
}
