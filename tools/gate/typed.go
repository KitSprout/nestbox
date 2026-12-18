package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// typedPackage is one of the program's packages, its production files parsed
// and type-checked for one platform.
type typedPackage struct {
	path  string // import path
	files []*ast.File
	info  *types.Info
	pkg   *types.Package
}

// typedModule is the program's packages type-checked for darwin and for
// linux, so declarations and uses in files of either platform are seen.
// Test files are left out: a key read or a code emitted only by a test does
// not count.
type typedModule struct {
	module string
	root   string // the repository root with symbolic links resolved, as the go command gives paths
	fset   *token.FileSet
	runs   [][]*typedPackage // one list per platform
}

// typedPlatforms are the platforms the program is type-checked for.
var typedPlatforms = []string{"darwin", "linux"}

// loadTyped type-checks the program. The packages outside the module are
// read from the export data the go command writes for them, so only the
// program's own sources are parsed.
func loadTyped(e *env) (*typedModule, error) {
	if e.typed != nil || e.typedErr != nil {
		return e.typed, e.typedErr
	}
	e.typed, e.typedErr = loadTypedNow(e)
	return e.typed, e.typedErr
}

func loadTypedNow(e *env) (*typedModule, error) {
	mod, err := e.command(e.goDir, nil, "go", "list", "-m")
	if err != nil {
		return nil, fmt.Errorf("go list -m: %v%s", err, lastLines(mod, 10))
	}
	tm := &typedModule{module: strings.TrimSpace(mod), root: e.root, fset: token.NewFileSet()}
	if real, err := filepath.EvalSymlinks(e.root); err == nil {
		tm.root = real
	}
	for _, goos := range typedPlatforms {
		run, err := typeCheck(e, tm, goos)
		if err != nil {
			return nil, err
		}
		tm.runs = append(tm.runs, run)
	}
	return tm, nil
}

type exportedPackage struct {
	ImportPath, Dir, Export string
	GoFiles                 []string
	Standard                bool
	Error                   *struct{ Err string }
}

func typeCheck(e *env, tm *typedModule, goos string) ([]*typedPackage, error) {
	out, err := e.commandOut(e.goDir, []string{"GOOS=" + goos}, "go", "list", "-export", "-deps",
		"-json=ImportPath,Dir,Export,GoFiles,Standard,Error", "./...")
	if err != nil {
		return nil, fmt.Errorf("go list -export for %s: %v%s", goos, err, lastLines(out, 10))
	}
	exports := map[string]string{}
	var own []exportedPackage
	dec := json.NewDecoder(bytes.NewReader([]byte(out)))
	for dec.More() {
		var p exportedPackage
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("go list -export for %s: %v", goos, err)
		}
		if p.Error != nil {
			return nil, fmt.Errorf("%s for %s: %s", p.ImportPath, goos, p.Error.Err)
		}
		exports[p.ImportPath] = p.Export
		if !p.Standard && (p.ImportPath == tm.module || strings.HasPrefix(p.ImportPath, tm.module+"/")) {
			own = append(own, p)
		}
	}
	sort.Slice(own, func(i, j int) bool { return own[i].ImportPath < own[j].ImportPath })
	imp := importer.ForCompiler(tm.fset, "gc", func(path string) (io.ReadCloser, error) {
		f, ok := exports[path]
		if !ok || f == "" {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(f)
	})
	var run []*typedPackage
	for _, p := range own {
		tp := &typedPackage{path: p.ImportPath, info: &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{},
			Defs:  map[*ast.Ident]types.Object{},
			Uses:  map[*ast.Ident]types.Object{},
		}}
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(tm.fset, filepath.Join(p.Dir, name), nil, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			tp.files = append(tp.files, f)
		}
		conf := types.Config{Importer: imp}
		tp.pkg, err = conf.Check(p.ImportPath, tm.fset, tp.files, tp.info)
		if err != nil {
			return nil, fmt.Errorf("type-checking %s for %s: %v", p.ImportPath, goos, err)
		}
		run = append(run, tp)
	}
	return run, nil
}

// commandOut runs name with args in dir and returns its standard output, or
// its standard error with the error.
func (e *env) commandOut(dir string, extraEnv []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stderr.String(), err
	}
	return stdout.String(), nil
}

// where gives a position as "path:line:col" relative to the repository root.
func (tm *typedModule) where(e *env, pos token.Pos) string {
	p := tm.fset.Position(pos)
	name := p.Filename
	if r, err := filepath.Rel(tm.root, name); err == nil && !strings.HasPrefix(r, "..") {
		name = r
	} else {
		name = rel(e, name)
	}
	return fmt.Sprintf("%s:%d:%d", name, p.Line, p.Column)
}

// constString returns the constant text value of x, if it has one.
func constString(info *types.Info, x ast.Expr) (string, bool) {
	tv, ok := info.Types[x]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}

// calleeFunc returns the function or method a call calls, when it is a named
// one (generic instantiations included).
func calleeFunc(info *types.Info, call *ast.CallExpr) *types.Func {
	fun := ast.Unparen(call.Fun)
	switch f := fun.(type) {
	case *ast.IndexExpr:
		fun = f.X
	case *ast.IndexListExpr:
		fun = f.X
	}
	var id *ast.Ident
	switch f := fun.(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	default:
		return nil
	}
	fn, _ := info.Uses[id].(*types.Func)
	return fn
}

// isFunc reports whether fn is the package-level function or method name of
// the package at path pkgPath.
func isFunc(fn *types.Func, pkgPath, name string) bool {
	return fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == pkgPath && fn.Name() == name
}

// namedPath returns "pkgpath.Name" for a named type, or a pointer to one.
func namedPath(t types.Type) string {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return ""
	}
	return n.Obj().Pkg().Path() + "." + n.Obj().Name()
}

// usedObject returns the object an identifier or a qualified identifier
// (pkg.Name) stands for.
func usedObject(info *types.Info, x ast.Expr) types.Object {
	switch v := ast.Unparen(x).(type) {
	case *ast.Ident:
		return info.Uses[v]
	case *ast.SelectorExpr:
		return info.Uses[v.Sel]
	}
	return nil
}
