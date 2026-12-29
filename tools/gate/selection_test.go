package main

import (
	"reflect"
	"testing"
)

// A small graph: clock <- logx <- events <- core <- folders <- app <- main;
// folders' tests use coretest; online imports only core.
func selectionGraph() map[string]*listedPackage {
	const m, d = "nestbox", "/r/go"
	in := func(n string) string { return m + "/internal/" + n }
	pkg := func(path, dir string, deps []string, testImports ...string) *listedPackage {
		return &listedPackage{ImportPath: path, Dir: d + dir, Deps: deps, TestImports: testImports}
	}
	pkgs := []*listedPackage{
		pkg(in("clock"), "/internal/clock", nil),
		pkg(in("logx"), "/internal/logx", []string{in("clock")}),
		pkg(in("events"), "/internal/events", []string{in("clock"), in("logx")}),
		pkg(in("core"), "/internal/core", []string{in("clock"), in("logx"), in("events")}),
		pkg(in("core/confirm"), "/internal/core/confirm", []string{in("clock")}),
		pkg(in("coretest"), "/internal/coretest", []string{in("clock"), in("logx"), in("events"), in("core")}),
		pkg(in("folders"), "/internal/folders", []string{in("core"), in("events"), in("logx"), in("clock")}, in("coretest")),
		pkg(in("online"), "/internal/online", []string{in("core"), in("events"), in("logx"), in("clock")}),
		pkg(in("app"), "/internal/app", []string{in("folders"), in("online"), in("core"), in("events"), in("logx"), in("clock")}),
		pkg(m, "", []string{in("app"), in("folders"), in("online"), in("core"), in("events"), in("logx"), in("clock")}),
	}
	out := map[string]*listedPackage{}
	for _, p := range pkgs {
		out[p.ImportPath] = p
	}
	return out
}

func TestSelection(t *testing.T) {
	const m = "nestbox"
	in := func(n string) string { return m + "/internal/" + n }
	core := []string{in("core"), in("core/confirm")}
	cases := []struct {
		name        string
		changed     []string
		plain, race []string
		gate        bool
	}{
		{"nothing changed", nil, nil, nil, false},
		{"only documents", []string{"README.md", "tools/check-public.allow"}, nil, nil, false},
		{"a feature module", []string{"go/internal/online/online.go"},
			[]string{m, in("app"), in("online")}, []string{in("online")}, false},
		{"a test file only", []string{"go/internal/folders/folders_test.go"},
			[]string{in("folders")}, []string{in("folders")}, false},
		{"a foundation package: importers, and the core with race",
			[]string{"go/internal/logx/logx.go"},
			[]string{m, in("app"), in("core"), in("core/confirm"), in("coretest"), in("events"), in("folders"), in("logx"), in("online")},
			append(core, in("logx")), false},
		{"the core harness: the packages whose tests use it",
			[]string{"go/internal/coretest/harness.go"},
			[]string{in("coretest"), in("folders")}, []string{in("coretest")}, false},
		{"go.mod: everything", []string{"go/go.mod"}, []string{"./..."}, []string{"./..."}, true},
		{"go.mod and the gate, in either order", []string{"go/go.mod", "tools/gate/main.go"}, []string{"./..."}, []string{"./..."}, true},
		{"the workflow that the gate's tests read", []string{".github/workflows/ci.yml"}, nil, nil, true},
		{"the gate itself", []string{"tools/gate/imports.go"}, nil, nil, true},
		{"a deleted package's file: its folder is gone", []string{"go/internal/gone/gone.go"}, nil, nil, false},
		{"a testdata file: the package's tests", []string{"go/internal/app/testdata/x.json"},
			[]string{in("app")}, []string{in("app")}, false},
		{"a Go file under testdata: the package's tests", []string{"go/internal/online/testdata/formats/v1/x.go"},
			[]string{in("online")}, []string{in("online")}, false},
		{"an embedded file in a sub-folder: the package and its importers", []string{"go/internal/online/static/page.html"},
			[]string{m, in("app"), in("online")}, []string{in("online")}, false},
		{"a non-Go file beside the main package", []string{"go/LICENSE.txt"}, []string{m}, []string{m}, false},
	}
	for _, c := range cases {
		got := selectTests(m, "/r", selectionGraph(), c.changed)
		if !reflect.DeepEqual(got.plain, c.plain) || !reflect.DeepEqual(got.race, c.race) || got.gate != c.gate {
			t.Errorf("%s:\n plain %q\n  want %q\n race %q\n  want %q\n gate %v want %v (%s)",
				c.name, got.plain, c.plain, got.race, c.race, got.gate, c.gate, got.why)
		}
		if got.why == "" {
			t.Errorf("%s: no reason given", c.name)
		}
	}
}
