package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
)

// The parts that Claude Code may come to do itself. Who does one is said in one place,
// which everything that depends on it asks, and what the part is made of is used by the
// files of that place alone: another file that used it would go on doing the part when
// somebody else does it. The README of this tool holds the same table, and a test
// compares the two. The third such part, a folder's server, is held by who asks the
// keeper (keeperasks.go).

// switchPoint is a part of nestbox, where it says who does it, and what only the files
// of that place use.
type switchPoint struct {
	part  string
	says  string   // the function that says who does it, "<package under internal>.<name>"
	in    []string // the files, or folders ending in "/", under go/internal
	uses  []string // package-level constants, variables and functions, "<package>.<name>"
	texts []string // texts, wherever they stand in a longer one
}

const (
	switchPointsStart = "<!-- switch points table -->"
	switchPointsEnd   = "<!-- end switch points table -->"
)

var defaultSwitchPoints = []switchPoint{
	{"start at boot", "sysservice.starterOf", []string{"sysservice/"}, []string{"layout.Layout.S6KeeperEnv"},
		[]string{"LaunchAgents", "LaunchDaemons", "launchctl", "loginctl", "s6-svc", "service.env", "systemctl", "/systemd/user"}},
	{"the reminder of the login's end", "login.Module.remindedBy", []string{"login/decls.go", "login/reminder.go"}, []string{"login.codeExpiring", "login.keyRemindDays"}, nil},
}

// holds reports whether the file, by its path under go/internal, is of the place.
func (s switchPoint) holds(file string) bool {
	return slices.ContainsFunc(s.in, func(in string) bool {
		return file == in || strings.HasSuffix(in, "/") && strings.HasPrefix(file, in)
	})
}

// checkSwitchPoints returns the problems of the table: a use outside the place, and, in
// a whole tree, what is not there any more or is asked by nobody.
func checkSwitchPoints(e *env, tm *typedModule, table []switchPoint) []string {
	problems, seen := map[string]bool{}, map[string]bool{}
	for _, run := range tm.runs {
		for _, p := range run {
			if classify(tm.module, p.path).kind == kindTestSupport {
				continue
			}
			for _, f := range p.files {
				scanSwitchPoints(e, tm, p, f, table, problems, seen)
			}
		}
	}
	if !e.partial {
		for _, s := range table {
			for _, what := range slices.Concat([]string{s.says}, s.uses, s.texts) {
				if !seen[what] {
					problems[fmt.Sprintf("%s: %s is used nowhere; put the table of tools/gate/switchpoints.go and of the README right", s.part, what)] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(problems))
}

func scanSwitchPoints(e *env, tm *typedModule, p *typedPackage, f *ast.File, table []switchPoint, problems, seen map[string]bool) {
	file := strings.TrimPrefix(tm.where(e, f.Pos()), "go/internal/")
	file, _, _ = strings.Cut(file, ":")
	in := func(pkg *types.Package) string { return strings.TrimPrefix(pkg.Path(), tm.module+"/internal/") }
	note := func(s switchPoint, what string, at token.Pos) {
		seen[what] = true
		if !s.holds(file) {
			problems[fmt.Sprintf("%s: %s belongs to %s, which Claude Code may come to do; ask %s who does it, and use it only in %s", tm.where(e, at), what, s.part, s.says,
				strings.Join(s.in, ", "))] = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ImportSpec:
			return false
		case *ast.Ident:
			o := p.info.Uses[x]
			if o == nil || o.Pkg() == nil {
				return true
			}
			name := in(o.Pkg()) + "." + o.Name()
			if fn, ok := o.(*types.Func); ok {
				name = wayName(in, fn)
			} else if o.Parent() != o.Pkg().Scope() {
				return true
			}
			for _, s := range table {
				if name == s.says {
					seen[name] = true
				}
				if slices.Contains(s.uses, name) {
					note(s, name, x.Pos())
				}
			}
		case *ast.BasicLit:
			v := p.info.Types[x].Value
			if v == nil || v.Kind() != constant.String {
				return true
			}
			for _, s := range table {
				for _, text := range s.texts {
					if strings.Contains(constant.StringVal(v), text) {
						note(s, text, x.Pos())
					}
				}
			}
		}
		return true
	})
}

// switchPointRows renders the table as the README holds it.
func switchPointRows(table []switchPoint) [][]string {
	ticked := func(list []string) string {
		var out []string
		for _, s := range list {
			out = append(out, "`"+s+"`")
		}
		return strings.Join(out, ", ")
	}
	var out [][]string
	for _, s := range table {
		out = append(out, []string{s.part, ticked([]string{s.says}), ticked(s.in), ticked(slices.Concat(s.uses, s.texts))})
	}
	return out
}
