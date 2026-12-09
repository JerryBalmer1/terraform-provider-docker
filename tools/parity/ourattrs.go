package main

// renames.json is the hand-maintained source of the kreuzwerker -> ours attribute map (its generator,
// build_renames.py, depended on the pre-Pass-5 schema and is gone). CheckOurAttrs keeps it honest from our side: every
// row that names one of our attributes (our_attr) must name an attribute that exists in the current genskill
// reference, so a rename or removal in the provider cannot leave a stale row behind. CheckAttrs covers the other
// side (every kreuzwerker attribute has a row) and CheckPrevious our own pre-Pass-5 attributes.

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/JerryBalmer1/terraform-provider-docker/tools/parity/paritydata"
)

var refBlockName = regexp.MustCompile("`([A-Za-z0-9_]+)` " + `\((?:list|set|single|map)`)

// ParseReferenceBlocks reads the "Nested blocks:" lines of a genskill reference directory (the attribute tables list
// only attributes): every block of every page, as an Attr with its full dotted path and Kind "block".
func ParseReferenceBlocks(dir string) ([]paritydata.Attr, error) {
	pages, err := filepath.Glob(filepath.Join(dir, "*.md"))
	if err != nil {
		return nil, err
	}
	var out []paritydata.Attr
	for _, p := range pages {
		typ := strings.TrimSuffix(filepath.Base(p), ".md")
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		prefix := ""
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimRight(sc.Text(), "\r")
			if m := refNest.FindStringSubmatch(line); m != nil {
				prefix = m[1] + "."
			} else if strings.HasPrefix(line, "## ") {
				prefix = ""
			}
			if rest, ok := strings.CutPrefix(line, "Nested blocks:"); ok {
				for _, m := range refBlockName.FindAllStringSubmatch(rest, -1) {
					out = append(out, paritydata.Attr{Type: typ, Path: prefix + m[1], Kind: "block"})
				}
			}
		}
		f.Close()
		if err := sc.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CheckOurAttrs returns the rows whose our_attr is not an attribute of the type's current schema (kind "stale").
func CheckOurAttrs(cur []paritydata.Attr, doc RenamesDoc) []AttrProblem {
	have := map[[2]string]bool{}
	for _, a := range cur {
		have[[2]string{a.Type, a.Path}] = true
	}
	var out []AttrProblem
	for _, r := range doc.Renames {
		if r.OurAttr == nil || *r.OurAttr == "" {
			continue
		}
		if have[[2]string{r.Type, *r.OurAttr}] {
			continue
		}
		kw := ""
		if r.KreuzwerkerAttr != nil {
			kw = *r.KreuzwerkerAttr
		}
		out = append(out, AttrProblem{Type: r.Type, Path: *r.OurAttr, Kind: "stale",
			Reason: "our_attr is not an attribute of " + r.Type + " in the current schema (kreuzwerker " + kw + ")"})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return strings.Compare(out[i].Path, out[j].Path) < 0
	})
	return out
}

// countOurAttrs is the number of rows that name one of our attributes.
func countOurAttrs(doc RenamesDoc) int {
	n := 0
	for _, r := range doc.Renames {
		if r.OurAttr != nil && *r.OurAttr != "" {
			n++
		}
	}
	return n
}
