package main

import (
	"fmt"
	"slices"
	"strings"
)

// The program's packages: the one table the import rules work from. A row is
// a layer or a group of packages; a package may carry what ends it (until)
// or be planned. The README of this tool holds the same table, and a test
// compares the two.

// tablePackage is one package of a row. name is the folder under internal/
// (or "cmd/<name>"). until, in words a reader of the repository understands,
// says what ends a package that is there only for now. planned marks a
// package the architecture lists that does not exist yet. apart names
// sub-packages of this package that never import each other.
type tablePackage struct {
	name    string
	until   string
	planned bool
	apart   []string
}

type tableRow struct {
	layer     string
	kind      kind
	level     int // of a foundation row
	pkgs      []tablePackage
	mayImport string
	until     string // what ends a row that stands only for now
}

type packageTable struct {
	rows []tableRow
}

const (
	tableStart = "<!-- package table -->"
	tableEnd   = "<!-- end package table -->"
)

var defaultTable = &packageTable{rows: []tableRow{
	{layer: "foundation 1", kind: kindFoundation, level: 1, mayImport: "none of the module", pkgs: pkgs(
		"clock", "layout", "decl", "ipc", "api", "schedule")},
	{layer: "foundation 2", kind: kindFoundation, level: 2, mayImport: "foundation 1", pkgs: pkgs(
		"logx", "docgen")},
	{layer: "foundation 3", kind: kindFoundation, level: 3, mayImport: "foundation 1-2", pkgs: pkgs(
		"fsx", "proc")},
	{layer: "foundation 4", kind: kindFoundation, level: 4, mayImport: "foundation 1-3", pkgs: pkgs(
		"settings", "store", "ccsettings", "sysservice", "sysinfo", "claudecli", planned("claudetext"),
		"textfmt", "releases", "download", "switchlog")},
	{layer: "foundation 5", kind: kindFoundation, level: 5, mayImport: "foundation 1-4", pkgs: pkgs(
		"events", planned("claudecheck"), "manifest")},
	{layer: "extension", kind: kindFoundation, level: 6, mayImport: "foundation 1-5",
		until: "until extensions run through the warden", pkgs: pkgs("extension")},
	{layer: "core", kind: kindCore, mayImport: "foundation; a sub-package of `core` never imports `core` itself", pkgs: pkgs(
		"core")},
	{layer: "features", kind: kindFeature, mayImport: "core, foundation, their own sub-packages", pkgs: pkgs(
		"folders", "online", "launch", "changes", "sessions", "plugin", "status", "bootfile",
		planned("capabilities"), withApart(pkgUntil("versions", "until the two parts of the updates are one"), "claudever", "selfupdate"),
		"login", "usage", "resources", "backup", "inbox", "blocked", "extensions", "reports",
		planned("runs"), planned("triggers"), planned("summaries"))},
	{layer: "front ends", kind: kindFrontEnd, mayImport: "foundation", pkgs: pkgs(
		"cli", "hook", "mcp", "setup")},
	{layer: "keeper", kind: kindKeeper, mayImport: "foundation without `store` and `events`", pkgs: pkgs(
		"keeper")},
	{layer: "wiring", kind: kindApp, mayImport: "everything above except test support; `main`, the module's root, imports `app` alone", pkgs: pkgs(
		"app")},
	{layer: "release tool", kind: kindReleaseTool, mayImport: "foundation", pkgs: pkgs(
		"cmd/nestbox-release")},
	{layer: "test support", kind: kindTestSupport, mayImport: "anything; imported by tests only", pkgs: pkgs(
		"coretest", "clitest", "clocktest", "logtest", "fakerelease", "fakeclaude", "cmd/fakeclaude")},
}}

// pkgs builds a row's packages from names and ready packages.
func pkgs(items ...any) []tablePackage {
	out := make([]tablePackage, 0, len(items))
	for _, it := range items {
		switch v := it.(type) {
		case string:
			out = append(out, tablePackage{name: v})
		case tablePackage:
			out = append(out, v)
		}
	}
	return out
}

func planned(name string) tablePackage { return tablePackage{name: name, planned: true} }

func pkgUntil(name, until string) tablePackage { return tablePackage{name: name, until: until} }

func withApart(p tablePackage, subs ...string) tablePackage {
	p.apart = subs
	return p
}

// find returns the package of that name and its row.
func (t *packageTable) find(name string) (tablePackage, bool) {
	p, _, ok := t.lookup(name)
	return p, ok
}

func (t *packageTable) lookup(name string) (tablePackage, *tableRow, bool) {
	for i := range t.rows {
		for _, p := range t.rows[i].pkgs {
			if p.name == name {
				return p, &t.rows[i], true
			}
		}
	}
	return tablePackage{}, nil, false
}

// tableProblems compares the table with the packages that exist (import
// paths of the module): a listed package that is neither planned nor there is
// a stale row, and so is a part kept apart; a planned one that is there has its
// mark to take off.
func tableProblems(t *packageTable, module string, paths []string) []string {
	var out []string
	for _, row := range t.rows {
		for _, p := range row.pkgs {
			there := false
			prefix := module + "/" + folderOf(p.name)
			for _, path := range paths {
				if path == prefix || strings.HasPrefix(path, prefix+"/") {
					there = true
					break
				}
			}
			switch {
			case p.planned && there:
				out = append(out, fmt.Sprintf("%s is marked planned in the layer table but exists; take the mark off", p.name))
			case !p.planned && !there:
				out = append(out, fmt.Sprintf("%s is in the layer table but not there; remove the row, or mark it planned", p.name))
			case there:
				for _, sub := range p.apart {
					if !slices.ContainsFunc(paths, func(path string) bool { return path == prefix+"/"+sub }) {
						out = append(out, fmt.Sprintf("%s, a part of %s that stays apart by the layer table, is not there; take the mark off", sub, p.name))
					}
				}
			}
		}
	}
	return out
}

// apart says whether the sub-packages x and y of the feature name never
// import each other.
func (t *packageTable) apart(name, x, y string) bool {
	p, _, ok := t.lookup(name)
	if !ok {
		return false
	}
	hx, hy := false, false
	for _, s := range p.apart {
		hx = hx || s == x
		hy = hy || s == y
	}
	return hx && hy
}

// folderOf is a package's folder under the module root.
func folderOf(name string) string {
	if strings.HasPrefix(name, "cmd/") {
		return name
	}
	return "internal/" + name
}

// tableRows renders the table as the README holds it: layer, packages, may
// import, and the words of what is temporary or planned.
func tableRows(t *packageTable) [][]string {
	var out [][]string
	for _, row := range t.rows {
		var names, notes []string
		for _, p := range row.pkgs {
			names = append(names, "`"+p.name+"`")
			switch {
			case p.planned:
				notes = append(notes, "`"+p.name+"`: planned")
			case p.until != "":
				notes = append(notes, "`"+p.name+"`: "+p.until)
			}
			if len(p.apart) > 0 {
				notes = append(notes, "`"+strings.Join(p.apart, "` and `")+"` of `"+p.name+"` never import each other")
			}
		}
		note := strings.Join(notes, "; ")
		if row.until != "" {
			note = row.until
			if len(notes) > 0 {
				note += "; " + strings.Join(notes, "; ")
			}
		}
		out = append(out, []string{row.layer, strings.Join(names, ", "), row.mayImport, note})
	}
	return out
}

// parseReadmeTable reads the package table of the README.
func parseReadmeTable(text string) ([][]string, error) {
	return parseMarkedTable(text, tableStart, tableEnd)
}

// parseMarkedTable reads the table between the two markers of the README.
func parseMarkedTable(text, start, end string) ([][]string, error) {
	_, rest, ok := strings.Cut(text, start)
	if !ok {
		return nil, fmt.Errorf("the README has no %s", start)
	}
	body, _, ok := strings.Cut(rest, end)
	if !ok {
		return nil, fmt.Errorf("the README has no %s", end)
	}
	var rows [][]string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			continue
		}
		line = strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
		cells := strings.Split(line, "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		rows = append(rows, cells)
	}
	if len(rows) < 2 {
		return nil, fmt.Errorf("the README's table has no rows")
	}
	return rows[2:], nil // header and separator
}

// compareRows says how the README's rows differ from the code's, by layer, in
// both directions.
func compareRows(code, readme [][]string) []string { return compareRowsOf("layer", code, readme) }

// compareRowsOf is compareRows for a table whose first column is a what.
func compareRowsOf(what string, code, readme [][]string) []string {
	var out []string
	byLayer := func(rows [][]string) map[string][]string {
		m := map[string][]string{}
		for _, r := range rows {
			if m[r[0]] != nil {
				out = append(out, fmt.Sprintf("%s %q stands twice", what, r[0]))
			}
			m[r[0]] = r
		}
		return m
	}
	c, r := byLayer(code), byLayer(readme)
	for _, row := range code {
		other, ok := r[row[0]]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s %q is in the code but missing from the README table", what, row[0]))
		case strings.Join(other, "|") != strings.Join(row, "|"):
			out = append(out, fmt.Sprintf("%s %q differs: code %q, README %q", what, row[0], row[1:], other[1:]))
		}
	}
	for _, row := range readme {
		if _, ok := c[row[0]]; !ok {
			out = append(out, fmt.Sprintf("%s %q is in the README table but not in the code", what, row[0]))
		}
	}
	return out
}
