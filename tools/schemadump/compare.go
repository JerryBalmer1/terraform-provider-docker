package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Break kinds (the text after the colon in a break id).
const (
	BreakRemoved           = "removed"
	BreakTypeChanged       = "type-changed"
	BreakOptionalToReq     = "optional-to-required"
	BreakOptionalRemoved   = "optional-removed"
	BreakNewRequired       = "new-required"
	BreakComputedRemoved   = "computed-removed"
	BreakWriteOnlyRemoved  = "write-only-removed"
	BreakSensitiveRemoved  = "sensitive-removed"
	BreakMaxItemsDecreased = "max-items-decreased"
)

// Break is one breaking change between two schemas. ID is "<kind>.<name>[.<attr path>]:<break kind>"; the path joins
// nested block and attribute names with dots.
type Break struct {
	ID  string
	Msg string
}

func mkBreak(prefix, path, kind, msg string) Break {
	id := prefix
	if path != "" {
		id += "." + path
	}
	return Break{ID: id + ":" + kind, Msg: msg}
}

// Compare lists every breaking change from old to new, sorted by ID. Additions are not breaks, except a new required
// attribute (or required block) on an existing type or inside a new nested block; a brand-new type's required
// attributes are fine.
func Compare(old, new *Doc) []Break {
	var out []Break
	for _, k := range kinds {
		for name, ob := range old.Kinds[k] {
			prefix := k + "." + name
			nb, ok := new.Kinds[k][name]
			if !ok {
				out = append(out, Break{ID: prefix + ":" + BreakRemoved, Msg: k + " " + name + " was removed"})
				continue
			}
			out = compareBlock(out, prefix, "", ob, nb)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func compareBlock(out []Break, prefix, path string, o, n *Block) []Break {
	if o.Nesting != n.Nesting {
		out = append(out, mkBreak(prefix, path, BreakTypeChanged, fmt.Sprintf("block nesting changed %s -> %s", o.Nesting, n.Nesting)))
	}
	if n.MinItems > o.MinItems {
		out = append(out, mkBreak(prefix, path, BreakNewRequired, fmt.Sprintf("min_items raised %d -> %d", o.MinItems, n.MinItems)))
	}
	if n.MaxItems != 0 && (o.MaxItems == 0 || n.MaxItems < o.MaxItems) {
		out = append(out, mkBreak(prefix, path, BreakMaxItemsDecreased, fmt.Sprintf("max_items lowered %d -> %d", o.MaxItems, n.MaxItems)))
	}
	for name, oa := range o.Attributes {
		p := join(path, name)
		na, ok := n.Attributes[name]
		if !ok {
			out = append(out, mkBreak(prefix, p, BreakRemoved, "attribute was removed"))
			continue
		}
		out = compareAttr(out, prefix, p, oa, na)
	}
	for name, na := range n.Attributes {
		if _, ok := o.Attributes[name]; !ok {
			out = checkNewAttr(out, prefix, join(path, name), na)
		}
	}
	for name, ob := range o.Blocks {
		p := join(path, name)
		nb, ok := n.Blocks[name]
		if !ok {
			out = append(out, mkBreak(prefix, p, BreakRemoved, "nested block was removed"))
			continue
		}
		out = compareBlock(out, prefix, p, ob, nb)
	}
	for name, nb := range n.Blocks {
		if _, ok := o.Blocks[name]; !ok {
			out = checkNewBlock(out, prefix, join(path, name), nb)
		}
	}
	return out
}

func compareAttr(out []Break, prefix, path string, o, n *Attr) []Break {
	if o.Type != n.Type {
		out = append(out, mkBreak(prefix, path, BreakTypeChanged, fmt.Sprintf("type changed %s -> %s", o.Type, n.Type)))
	}
	switch {
	case (o.Nested == nil) != (n.Nested == nil):
		out = append(out, mkBreak(prefix, path, BreakTypeChanged, "nested attribute changed to or from a plain attribute"))
	case o.Nested != nil:
		out = compareBlock(out, prefix, path, o.Nested, n.Nested)
	}
	if !o.Required && n.Required {
		out = append(out, mkBreak(prefix, path, BreakOptionalToReq, "attribute is now required"))
	}
	if o.Optional && !n.Optional && !n.Required {
		out = append(out, mkBreak(prefix, path, BreakOptionalRemoved, "attribute can no longer be set"))
	}
	if o.Computed && !n.Computed {
		out = append(out, mkBreak(prefix, path, BreakComputedRemoved, "attribute is no longer computed"))
	}
	if o.WriteOnly && !n.WriteOnly {
		out = append(out, mkBreak(prefix, path, BreakWriteOnlyRemoved, "attribute is no longer write-only"))
	}
	if o.Sensitive && !n.Sensitive {
		out = append(out, mkBreak(prefix, path, BreakSensitiveRemoved, "attribute is no longer sensitive"))
	}
	return out
}

// checkNewAttr flags a required attribute that did not exist before, and recurses into a new nested attribute.
func checkNewAttr(out []Break, prefix, path string, a *Attr) []Break {
	if a.Required {
		out = append(out, mkBreak(prefix, path, BreakNewRequired, "new required attribute"))
	}
	if a.Nested != nil {
		out = checkNewBlock(out, prefix, path, a.Nested)
	}
	return out
}

// checkNewBlock flags what a new nested block forces on existing configurations: required content inside it.
func checkNewBlock(out []Break, prefix, path string, b *Block) []Break {
	if b.MinItems > 0 {
		out = append(out, mkBreak(prefix, path, BreakNewRequired, "new nested block with min_items > 0"))
	}
	for name, a := range b.Attributes {
		out = checkNewAttr(out, prefix, join(path, name), a)
	}
	for name, c := range b.Blocks {
		out = checkNewBlock(out, prefix, join(path, name), c)
	}
	return out
}

// Accepted is one entry of reference/schema/accepted-breaks.json: an intended break and why it is acceptable.
type Accepted struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// Verdict is the outcome of Evaluate.
type Verdict struct {
	Breaks   []Break    // breaks not accepted
	Accepted []Accepted // accepted entries that matched a break
	Stale    []Accepted // accepted entries that matched no break (reported, never fail)
	Invalid  []Accepted // entries without an id or without a reason: always a failure
}

// OK reports whether the schema is compatible.
func (v Verdict) OK() bool { return len(v.Breaks) == 0 && len(v.Invalid) == 0 }

// Evaluate applies the accepted list to the breaks. An accepted entry needs a non-blank reason: an entry without one
// never accepts anything and fails the check.
func Evaluate(breaks []Break, accepted []Accepted) Verdict {
	var v Verdict
	byID := map[string]Accepted{}
	for _, a := range accepted {
		if strings.TrimSpace(a.ID) == "" || strings.TrimSpace(a.Reason) == "" {
			v.Invalid = append(v.Invalid, a)
			continue
		}
		byID[a.ID] = a
	}
	matched := map[string]bool{}
	for _, b := range breaks {
		if a, ok := byID[b.ID]; ok {
			matched[b.ID] = true
			v.Accepted = append(v.Accepted, a)
			continue
		}
		v.Breaks = append(v.Breaks, b)
	}
	for _, a := range accepted {
		if _, ok := byID[a.ID]; ok && !matched[a.ID] {
			v.Stale = append(v.Stale, a)
		}
	}
	return v
}

// LoadAccepted reads accepted-breaks.json (a JSON array of {"id","reason"}); a missing file is an empty list.
func LoadAccepted(path string) ([]Accepted, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a []Accepted
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return a, nil
}

var schemaFile = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?\.json$`)

// SemverKey is a parsed release file name.
type SemverKey struct {
	Major, Minor, Patch int
	Pre                 string
}

// ParseSchemaFile parses "v0.3.0.json" / "v1.0.0-rc.1.json".
func ParseSchemaFile(name string) (SemverKey, bool) {
	m := schemaFile.FindStringSubmatch(name)
	if m == nil {
		return SemverKey{}, false
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	c, _ := strconv.Atoi(m[3])
	return SemverKey{a, b, c, m[4]}, true
}

// Less orders by major, minor, patch; a prerelease sorts below its release.
func (k SemverKey) Less(o SemverKey) bool {
	if k.Major != o.Major {
		return k.Major < o.Major
	}
	if k.Minor != o.Minor {
		return k.Minor < o.Minor
	}
	if k.Patch != o.Patch {
		return k.Patch < o.Patch
	}
	if k.Pre == o.Pre {
		return false
	}
	if k.Pre == "" {
		return false
	}
	if o.Pre == "" {
		return true
	}
	return k.Pre < o.Pre
}

// NewestSchema returns the file name of the newest vX.Y.Z.json in dir.
func NewestSchema(dir string) (string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	best, bestKey := "", SemverKey{}
	for _, e := range ents {
		k, ok := ParseSchemaFile(e.Name())
		if !ok {
			continue
		}
		if best == "" || bestKey.Less(k) {
			best, bestKey = e.Name(), k
		}
	}
	if best == "" {
		return "", fmt.Errorf("no vX.Y.Z.json schema in %s", dir)
	}
	return best, nil
}
