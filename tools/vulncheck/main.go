// Command vulncheck reads the `govulncheck -format json` stream (a file argument, or stdin) and reports it.
//
//	go run ./tools/vulncheck govulncheck.json     # Invoke-Build VulnCheck
//
// A finding whose trace starts at a function (symbol level) means the code of this module can reach the
// vulnerable function: it is printed under CALLED and the exit code is 1. Findings at package or module level
// (imported or required, never called) are printed under INFORMATIONAL with their OSV id, the fixed version and the
// module; they do not fail. Exit codes: 0 nothing called, 1 called finding, 2 unreadable input.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

type frame struct {
	Module   string `json:"module"`
	Version  string `json:"version"`
	Package  string `json:"package"`
	Function string `json:"function"`
}

type message struct {
	OSV *struct {
		ID      string `json:"id"`
		Summary string `json:"summary"`
	} `json:"osv"`
	Finding *struct {
		OSV          string  `json:"osv"`
		FixedVersion string  `json:"fixed_version"`
		Trace        []frame `json:"trace"`
	} `json:"finding"`
}

type item struct {
	ID, Module, Found, Fixed, Level, Where string
}

// analyze decodes the stream and returns the called and the informational findings plus the OSV summaries.
func analyze(r io.Reader) (called, info []item, summary map[string]string, err error) {
	summary = map[string]string{}
	dec := json.NewDecoder(r)
	seen := map[string]bool{}
	for {
		var m message
		if err = dec.Decode(&m); err == io.EOF {
			err = nil
			break
		} else if err != nil {
			return nil, nil, nil, err
		}
		if m.OSV != nil {
			summary[m.OSV.ID] = m.OSV.Summary
		}
		f := m.Finding
		if f == nil || len(f.Trace) == 0 {
			continue
		}
		top := f.Trace[0]
		it := item{ID: f.OSV, Module: top.Module, Found: top.Version, Fixed: f.FixedVersion}
		switch {
		case top.Function != "":
			it.Level = "symbol"
			it.Where = top.Package + "." + top.Function
		case top.Package != "":
			it.Level, it.Where = "package", top.Package
		default:
			it.Level, it.Where = "module", top.Module
		}
		key := it.ID + "|" + it.Level + "|" + it.Where
		if seen[key] {
			continue
		}
		seen[key] = true
		if it.Level == "symbol" {
			called = append(called, it)
		} else {
			info = append(info, it)
		}
	}
	for _, s := range [][]item{called, info} {
		sort.Slice(s, func(i, j int) bool { return s[i].ID+s[i].Where < s[j].ID+s[j].Where })
	}
	return called, info, summary, nil
}

func print(w io.Writer, title string, items []item, summary map[string]string) {
	// One block per OSV id and module; the symbols or packages it reaches are listed (first five).
	type group struct {
		it    item
		where []string
	}
	var order []string
	groups := map[string]*group{}
	for _, it := range items {
		k := it.ID + "|" + it.Module
		g := groups[k]
		if g == nil {
			g = &group{it: it}
			groups[k] = g
			order = append(order, k)
		}
		g.where = append(g.where, it.Level+" "+it.Where)
	}
	fmt.Fprintf(w, "%s: %d finding(s) in %d advisory/module pair(s)\n", title, len(items), len(order))
	for _, k := range order {
		g := groups[k]
		fixed := g.it.Fixed
		if fixed == "" {
			fixed = "no fix released"
		}
		fmt.Fprintf(w, "  %s  %s@%s  fixed in %s\n", g.it.ID, g.it.Module, g.it.Found, fixed)
		if s := strings.TrimSpace(summary[g.it.ID]); s != "" {
			fmt.Fprintf(w, "      %s\n", s)
		}
		shown := g.where
		if len(shown) > 5 {
			shown = shown[:5]
		}
		fmt.Fprintf(w, "      reaches: %s", strings.Join(shown, ", "))
		if len(g.where) > len(shown) {
			fmt.Fprintf(w, " (and %d more)", len(g.where)-len(shown))
		}
		fmt.Fprintln(w)
	}
}

func main() {
	var in io.Reader = os.Stdin
	if len(os.Args) > 1 {
		f, err := os.Open(os.Args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer f.Close()
		in = f
	}
	called, info, summary, err := analyze(in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "vulncheck: cannot read govulncheck JSON:", err)
		os.Exit(2)
	}
	print(os.Stdout, "INFORMATIONAL: vulnerable code imported or required, never called", info, summary)
	print(os.Stdout, "CALLED: vulnerable code reachable from this module", called, summary)
	if len(called) > 0 {
		os.Exit(1)
	}
}
