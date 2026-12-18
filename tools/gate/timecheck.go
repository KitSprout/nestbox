package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// realTimeFuncs are the functions that read or wait on the real clock. Only
// the clock package may call them; everything else is given a clock, so tests
// can move time without waiting.
var realTimeFuncs = map[string]map[string]bool{
	"time":    set("Now", "Sleep", "After", "AfterFunc", "NewTimer", "NewTicker", "Tick", "Since", "Until"),
	"context": set("WithTimeout", "WithDeadline", "WithTimeoutCause", "WithDeadlineCause"),
}

// realTimeCalls returns each use of a real-time function in one Go file,
// called or taken as a value, as "file:line:col: pkg.Func". The packages are
// matched by their import name in the file, so a renamed import is caught; a
// dot import of either package is refused outright.
func realTimeCalls(name string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	local := map[string]string{} // import name in this file -> package path
	var out []string
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if realTimeFuncs[path] == nil {
			continue
		}
		n := path
		if imp.Name != nil {
			n = imp.Name.Name
		}
		switch n {
		case ".":
			out = append(out, fmt.Sprintf("%s: dot import of %q", fset.Position(imp.Pos()), path))
		case "_":
		default:
			local[n] = path
		}
	}
	if len(local) == 0 {
		return out, nil
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if path, ok := local[id.Name]; ok && realTimeFuncs[path][sel.Sel.Name] {
			out = append(out, fmt.Sprintf("%s: %s.%s", fset.Position(sel.Pos()), path, sel.Sel.Name))
		}
		return true
	})
	return out, nil
}

// stepTime reads every Go file of the program, test files included, except the
// clock package's own files and testdata, and fails on each real-time call.
func stepTime(e *env, r *report) {
	clockDir := filepath.Join(e.goDir, "internal", "clock")
	files := 0
	var found []string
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
		if !strings.HasSuffix(path, ".go") || filepath.Dir(path) == clockDir {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		calls, err := realTimeCalls(rel(e, path), src)
		if err != nil {
			return err
		}
		found = append(found, calls...)
		return nil
	})
	if err != nil {
		r.fail("%v", err)
		return
	}
	sort.Strings(found)
	for _, c := range found {
		r.fail("%s outside the clock package", c)
	}
	r.note("%d files read outside the clock package", files)
}
