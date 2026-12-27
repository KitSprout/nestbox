package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
)

// usesGlob says where one Go file first uses filepath.Glob, called or taken as a
// value; "" where it does not. A dot import of the package counts as its use.
func usesGlob(name string, src []byte) (string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	local := ""
	for _, imp := range f.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path != "path/filepath" {
			continue
		}
		local = "filepath"
		if imp.Name != nil {
			local = imp.Name.Name
		}
		if local == "." {
			return "has a dot import of path/filepath", nil
		}
	}
	at := ""
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && at == "" && sel.Sel.Name == "Glob" {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == local {
				at = fmt.Sprintf("uses filepath.Glob in line %d", fset.Position(sel.Pos()).Line)
			}
		}
		return at == ""
	})
	return at, nil
}

// checkPatterns is the part of the imports step on files that are looked for by
// a pattern: filepath.Glob reads the path of the folder as a part of it, and
// finds nothing in one whose name has a bracket.
func checkPatterns(e *env, r *report, module string) {
	found, err := productionFiles(e, module, usesGlob)
	if err != nil {
		r.fail("%v", err)
		return
	}
	for _, path := range slices.Sorted(maps.Keys(found)) {
		r.fail("go/%s %s; files are looked for by a pattern with fsx.Match, which takes the folder as it stands", path, found[path])
	}
}
