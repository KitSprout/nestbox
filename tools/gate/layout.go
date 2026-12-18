package main

import (
	"fmt"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// platformTags are the build tags a constraint may use: operating systems,
// architectures and unix. The program has one build variant; test-only
// behaviour is switched by a link-time variable, never a tag, so a file behind
// any other tag would be outside the checks.
var platformTags = set(
	// operating systems
	"aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios", "js", "linux", "nacl", "netbsd",
	"openbsd", "plan9", "solaris", "wasip1", "windows", "zos", "unix",
	// architectures
	"386", "amd64", "amd64p32", "arm", "armbe", "arm64", "arm64be", "loong64", "mips", "mipsle", "mips64",
	"mips64le", "mips64p32", "mips64p32le", "ppc", "ppc64", "ppc64le", "riscv", "riscv64", "s390", "s390x",
	"sparc", "sparc64", "wasm",
)

// constraintProblems returns a problem for each build constraint line of one
// Go file that uses a tag other than a platform's.
func constraintProblems(name string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.PackageClauseOnly|parser.ParseComments)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, g := range f.Comments {
		if g.Pos() >= f.Package {
			break
		}
		for _, c := range g.List {
			if !constraint.IsGoBuild(c.Text) && !constraint.IsPlusBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			if err != nil {
				out = append(out, fmt.Sprintf("%s:%d: cannot read the build constraint %q: %v", name, fset.Position(c.Pos()).Line, c.Text, err))
				continue
			}
			var bad []string
			expr.Eval(func(tag string) bool {
				if !platformTags[tag] {
					bad = append(bad, tag)
				}
				return true
			})
			if len(bad) > 0 {
				sort.Strings(bad)
				out = append(out, fmt.Sprintf("%s:%d: the build constraint uses %s; only operating systems and architectures may be used, since the program has one build variant",
					name, fset.Position(c.Pos()).Line, strings.Join(bad, ", ")))
			}
		}
	}
	return out, nil
}

// treeProblems walks the program's module (testdata and hidden folders
// skipped, as go does) and reports what would put code outside the checks: a
// build constraint on a tag other than a platform's, and a go.mod other than
// the module's own, which makes a nested module that go list ./... leaves out.
func treeProblems(e *env) []string {
	var out []string
	err := filepath.WalkDir(e.goDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != e.goDir && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.Name() == "go.mod" && filepath.Dir(path) != e.goDir:
			out = append(out, fmt.Sprintf("%s: a nested module; its packages are outside the program's module and every check, so it is not allowed", rel(e, path)))
		case strings.HasSuffix(d.Name(), ".go"):
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			probs, err := constraintProblems(rel(e, path), src)
			if err != nil {
				out = append(out, err.Error())
				return nil
			}
			out = append(out, probs...)
		}
		return nil
	})
	if err != nil {
		out = append(out, fmt.Sprintf("walking %s: %v", rel(e, e.goDir), err))
	}
	return out
}
