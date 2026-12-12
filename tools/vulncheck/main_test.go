package main

import (
	"strings"
	"testing"
)

const stream = `{"config":{"protocol_version":"v1.0.0"}}
{"osv":{"id":"GO-1","summary":"called one"}}
{"osv":{"id":"GO-2","summary":"imported one"}}
{"finding":{"osv":"GO-1","fixed_version":"v1.2.3","trace":[{"module":"example.com/a","version":"v1.0.0","package":"example.com/a/p","function":"F"},{"module":"m","function":"main"}]}}
{"finding":{"osv":"GO-1","fixed_version":"v1.2.3","trace":[{"module":"example.com/a","version":"v1.0.0","package":"example.com/a/p","function":"F"}]}}
{"finding":{"osv":"GO-2","fixed_version":"v2.0.0","trace":[{"module":"example.com/b","version":"v1.0.0","package":"example.com/b/q"}]}}
{"finding":{"osv":"GO-3","trace":[{"module":"example.com/c","version":"v1.0.0"}]}}
`

func TestAnalyze(t *testing.T) {
	called, info, summary, err := analyze(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if len(called) != 1 || called[0].ID != "GO-1" || called[0].Level != "symbol" {
		t.Fatalf("called = %+v", called)
	}
	if len(info) != 2 || info[0].Level != "package" || info[1].Level != "module" {
		t.Fatalf("info = %+v", info)
	}
	if summary["GO-2"] != "imported one" {
		t.Fatalf("summary = %v", summary)
	}
}

func TestAnalyzeBadInput(t *testing.T) {
	if _, _, _, err := analyze(strings.NewReader("{not json")); err == nil {
		t.Fatal("want error")
	}
}
