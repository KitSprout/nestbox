package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The program's packages, by the part of the architecture they belong to.
// Every package of the module must be in this table; a new one is added here
// with its place.
var (
	// foundationLevel: a foundation package imports only lower levels.
	foundationLevel = map[string]int{
		"clock": 1, "layout": 1, "decl": 1, "ipc": 1, "api": 1,
		"logx": 2, "docgen": 2,
		"fsx": 3, "proc": 3,
		"settings": 4, "store": 4, "ccsettings": 4, "sysservice": 4, "sysinfo": 4,
		"claudecli": 4, "claudedist": 4, "releases": 4, "textfmt": 4, "switching": 4,
		"events": 5, "extension": 5,
	}
	featureModules = set("folders", "online", "launch", "changes", "sessions", "plugin", "status",
		"bootfile", "claudever", "selfupdate", "login", "usage", "resources", "backup", "inbox", "blocked",
		"extensions", "reports", "runs", "triggers", "sources", "summaries")
	frontEnds   = set("cli", "hook", "mcp", "setup")
	testSupport = set("coretest", "clitest", "clocktest", "logtest", "fakerelease", "fakeclaude")
	// keeperDenied: the keeper touches no database.
	keeperDenied = set("store", "events")
)

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

type kind int

const (
	kindUnknown kind = iota
	kindMain
	kindApp
	kindFoundation
	kindCore
	kindFeature
	kindFrontEnd
	kindKeeper
	kindReleaseTool
	kindTestSupport
)

// unit is a package's place: its kind, the top-level name under internal/
// (or under cmd/), and whether it is a sub-package of that name.
type unit struct {
	kind kind
	name string
	sub  bool
}

func classify(module, path string) unit {
	if path == module {
		return unit{kind: kindMain}
	}
	rest, ok := strings.CutPrefix(path, module+"/")
	if !ok {
		return unit{}
	}
	if cmd, ok := strings.CutPrefix(rest, "cmd/"); ok {
		switch cmd {
		case "nestbox-release":
			return unit{kindReleaseTool, cmd, false}
		case "fakeclaude":
			return unit{kindTestSupport, cmd, false}
		}
		return unit{}
	}
	in, ok := strings.CutPrefix(rest, "internal/")
	if !ok {
		return unit{}
	}
	name, _, sub := strings.Cut(in, "/")
	u := unit{name: name, sub: sub}
	switch {
	case name == "app":
		u.kind = kindApp
	case name == "core":
		u.kind = kindCore
	case name == "keeper":
		u.kind = kindKeeper
	case foundationLevel[name] > 0:
		u.kind = kindFoundation
	case featureModules[name]:
		u.kind = kindFeature
	case frontEnds[name]:
		u.kind = kindFrontEnd
	case testSupport[name]:
		u.kind = kindTestSupport
	}
	return u
}

// importProblem says why package from may not import package to, or returns
// "" when it may. test is true for an import made by the package's test files,
// which may also import the test-support packages and the package itself.
func importProblem(module, from, to string, test bool) string {
	f := classify(module, from)
	if f.kind == kindUnknown {
		return fmt.Sprintf("%s is not in the layer table", from)
	}
	if to != module && !strings.HasPrefix(to, module+"/") {
		return "" // the standard library and other modules are not restricted
	}
	if test && to == from {
		return ""
	}
	t := classify(module, to)
	if t.kind == kindUnknown {
		return fmt.Sprintf("%s is not in the layer table", to)
	}
	if t.kind == kindTestSupport {
		if test || f.kind == kindTestSupport {
			return ""
		}
		return "test support is imported only by test files"
	}
	if f.name == t.name && f.kind == t.kind && f.kind != kindMain {
		// Within one package tree; a core sub-package imports the foundation
		// and other core sub-packages, never the core root, so the root is
		// the one place modules meet.
		if f.kind == kindCore && f.sub && !t.sub {
			return "a core sub-package never imports the core root"
		}
		return ""
	}
	switch f.kind {
	case kindMain:
		if t.kind == kindApp {
			return ""
		}
		return "main imports only app"
	case kindApp, kindTestSupport:
		return ""
	case kindFoundation:
		if t.kind == kindFoundation && foundationLevel[t.name] < foundationLevel[f.name] {
			return ""
		}
		return "a foundation package imports only lower foundation levels"
	case kindCore:
		if t.kind == kindFoundation {
			return ""
		}
		return "the core imports only the foundation"
	case kindFeature:
		if t.kind == kindFoundation || t.kind == kindCore {
			return ""
		}
		return "a feature module imports only the core, the foundation and its own sub-packages"
	case kindFrontEnd, kindReleaseTool:
		if t.kind == kindFoundation {
			return ""
		}
		return "it imports only the foundation"
	case kindKeeper:
		if t.kind == kindFoundation && !keeperDenied[t.name] {
			return ""
		}
		return "the keeper imports only the foundation, without the database and events"
	}
	return "no rule allows it"
}

// listedPackage is what the gate reads of a package from go list.
type listedPackage struct {
	ImportPath   string
	Dir          string
	Imports      []string
	Deps         []string
	TestImports  []string
	XTestImports []string
	Error        *struct{ Err string }
}

// loadPackages lists the program's packages for darwin and for linux and
// merges the two, so imports made only on one platform are seen. It also
// returns the module path.
func loadPackages(e *env) (string, map[string]*listedPackage, error) {
	mod, err := e.command(e.goDir, nil, "go", "list", "-m")
	if err != nil {
		return "", nil, fmt.Errorf("go list -m: %v%s", err, lastLines(mod, 10))
	}
	module := strings.TrimSpace(mod)
	pkgs := map[string]*listedPackage{}
	for _, goos := range []string{"darwin", "linux"} {
		out, err := e.command(e.goDir, []string{"GOOS=" + goos}, "go", "list", "-e",
			"-json=ImportPath,Dir,Imports,Deps,TestImports,XTestImports,Error", "./...")
		if err != nil {
			return "", nil, fmt.Errorf("go list for %s: %v%s", goos, err, lastLines(out, 10))
		}
		dec := json.NewDecoder(bytes.NewReader([]byte(out)))
		for dec.More() {
			var p listedPackage
			if err := dec.Decode(&p); err != nil {
				return "", nil, fmt.Errorf("go list for %s: %v", goos, err)
			}
			have := pkgs[p.ImportPath]
			if have == nil {
				pkgs[p.ImportPath] = &p
				continue
			}
			have.Imports = union(have.Imports, p.Imports)
			have.Deps = union(have.Deps, p.Deps)
			have.TestImports = union(have.TestImports, p.TestImports)
			have.XTestImports = union(have.XTestImports, p.XTestImports)
			if have.Error == nil {
				have.Error = p.Error
			}
		}
	}
	return module, pkgs, nil
}

func union(a, b []string) []string {
	seen := set(a...)
	for _, s := range b {
		if !seen[s] {
			a = append(a, s)
			seen[s] = true
		}
	}
	return a
}

// sizeVerdict applies the package size limits to a count of non-test lines.
func sizeVerdict(lines int) (warn, fail bool) {
	return lines > 3000 && lines <= 5000, lines > 5000
}

// countLines counts the lines of the non-test Go files directly in dir, for
// every platform.
func countLines(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, d := range entries {
		name := d.Name()
		if d.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return 0, err
		}
		n += bytes.Count(b, []byte("\n"))
		if len(b) > 0 && b[len(b)-1] != '\n' {
			n++
		}
	}
	return n, nil
}

// stepImports checks that no code is hidden from go list (a build tag other
// than a platform's, a nested module), every import of the program's
// packages against the layer rules, and every package's size.
func stepImports(e *env, r *report) {
	for _, p := range treeProblems(e) {
		r.fail("%s", p)
	}
	module, pkgs, err := loadPackages(e)
	if err != nil {
		r.fail("%v", err)
		return
	}
	paths := make([]string, 0, len(pkgs))
	for p := range pkgs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	largest, largestLines := "", 0
	for _, path := range paths {
		p := pkgs[path]
		if p.Error != nil {
			r.fail("%s: %s", path, p.Error.Err)
		}
		if classify(module, path).kind == kindUnknown {
			r.fail("%s is not in the layer table; place it in the table at the top of tools/gate/imports.go", path)
		} else {
			problems := map[string]bool{}
			check := func(to string, test bool) {
				if why := importProblem(module, path, to, test); why != "" {
					where := "imports"
					if test {
						where = "test imports"
					}
					problems[fmt.Sprintf("%s %s %s: %s", path, where, to, why)] = true
				}
			}
			for _, to := range p.Imports {
				check(to, false)
			}
			for _, to := range append(append([]string{}, p.TestImports...), p.XTestImports...) {
				check(to, true)
			}
			for _, msg := range sortedKeys(problems) {
				r.fail("%s", msg)
			}
		}
		lines, err := countLines(p.Dir)
		if err != nil {
			r.fail("%s: counting lines: %v", path, err)
			continue
		}
		if lines > largestLines {
			largest, largestLines = path, lines
		}
		switch warn, fail := sizeVerdict(lines); {
		case fail:
			r.fail("%s has %d lines of non-test code; the limit is 5000", path, lines)
		case warn:
			r.warn("%s has %d lines of non-test code; over 3000 warns, over 5000 fails", path, lines)
		}
	}
	r.note("%d packages; largest %s with %d lines", len(pkgs), largest, largestLines)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
