package main

import (
	"go/ast"
	"go/types"
	"regexp"
	"strings"
)

// The kinds of thing the program declares, as the definitions step reads them:
// how a member is declared, where it is given to the program and what counts as
// its use. The decl package holds the same kinds with the checks it makes while
// the program is built (decl.Check). A new kind takes one row here.

const (
	kindKey     = "settings key"
	kindCode    = "event code"
	kindOp      = "operation"
	kindTool    = "tool"
	kindCommand = "command"
	kindTable   = "table"
	kindLimit   = "limit"
	kindFormat  = "format"
	kindHook    = "hook event"
)

type registry struct {
	kind   string         // what a problem calls a member
	many   string         // and the step's note many of them
	name   *regexp.Regexp // the form of a member's name
	nameIs string         // and the words for it

	// give is the method of decl.Decl a member is given to. A member is made by
	// a function that makes says yes to and bound to a package-level variable,
	// with options of the same package (Doc, Reserved, Shared); or it is a value
	// of the decl package's type value; with neither, give takes its name.
	give  string
	makes func(s *defScan, fn *types.Func) bool
	pkg   func(s *defScan) string // the package of makes
	value string

	doc  bool                        // it needs a text in Doc
	more func(s *defScan, v literal) // further checks of a value

	// use records what a call uses of the kind, and unused says what a member
	// lacks that no call uses. Without them being declared is the use: help, the
	// tool list, the status and the documents are made from the declarations.
	use    func(s *defScan, c callIn)
	unused string
}

// registries is the table. (Set in init, since its functions reach it again.)
var registries []*registry

func init() {
	registries = []*registry{
		{kind: kindKey, many: "settings keys", name: keyNamePattern, nameIs: "a dotted lowercase name", give: "Key", doc: true,
			makes: makesKey, pkg: func(s *defScan) string { return s.paths.settings },
			use: readsKey, unused: "is never read with Get or For outside the tests"},
		{kind: kindCode, many: "event codes", name: wordNamePattern, nameIs: "a lowercase name", give: "Code", doc: true,
			makes: makesCode, pkg: func(s *defScan) string { return s.paths.events },
			use: emitsCode, unused: "is never passed to the events store's or the core's Emit outside the tests"},
		{kind: kindOp, many: "operations", name: wordNamePattern, nameIs: "a lowercase name", give: "Op", value: "Op",
			more: checkOp, use: names(kindOp, "Handle"), unused: "has no handler outside the tests (Handle)"},
		{kind: kindTool, many: "tools", name: wordNamePattern, nameIs: "a lowercase name", give: "Tool", value: "Tool", more: checkTool},
		{kind: kindCommand, many: "commands", name: cmdNamePattern, nameIs: "lowercase words", give: "Command", value: "Command"},
		{kind: kindTable, many: "tables", name: wordNamePattern, nameIs: "a lowercase name", give: "Table"}, // used by a migration
		{kind: kindLimit, many: "limits", name: wordNamePattern, nameIs: "a lowercase name", give: "Limit", value: "Limit"},
		{kind: kindFormat, many: "formats", name: wordNamePattern, nameIs: "a lowercase name", give: "Format", value: "Format"},
		{kind: kindHook, many: "hook events", name: hookNamePattern, nameIs: "a name as Claude Code writes its hook events",
			give: "HookEvent", value: "HookEvent", doc: true, use: names(kindHook, "OnSignal", "OnHandSignal"),
			unused: "is never subscribed to with OnSignal or OnHandSignal outside the tests"},
	}
}

// makesKey: a function of the settings package that returns a key.
func makesKey(s *defScan, fn *types.Func) bool {
	sig, ok := fn.Type().(*types.Signature)
	return fn.Pkg().Path() == s.paths.settings && fn.Exported() && ok && sig.Recv() == nil && sig.Results().Len() == 1 &&
		namedPath(sig.Results().At(0).Type()) == s.paths.settings+".Key"
}

func makesCode(s *defScan, fn *types.Func) bool {
	return fn.Pkg().Path() == s.paths.events && fn.Name() == "Define"
}

// callIn is one call of a function with a name, in the package it stands in.
type callIn struct {
	in    *typedPackage
	call  *ast.CallExpr
	fn    *types.Func
	where string
}

// readsKey: a key is read through Get or For; the settings package also reads
// its own key through its other methods.
func readsKey(s *defScan, c callIn) {
	sel, ok := ast.Unparen(c.call.Fun).(*ast.SelectorExpr)
	if ok && (c.fn.Name() == "Get" || c.fn.Name() == "For" || c.in.path == s.paths.settings && isMethod(c.fn)) {
		s.usesVar(c.in.info, sel.X)
	}
}

// emitsCode: only the events store's emitting methods and the core's own
// emitting functions or methods (its sub-packages' included) count, not
// anything named Emit.
func emitsCode(s *defScan, c callIn) {
	from := c.fn.Pkg().Path()
	if (c.fn.Name() == "Emit" || c.fn.Name() == "EmitTx") &&
		(from == s.paths.events || from == s.paths.core || strings.HasPrefix(from, s.paths.core+"/")) {
		for _, a := range c.call.Args {
			s.usesVar(c.in.info, a)
		}
	}
}

func (s *defScan) usesVar(info *types.Info, x ast.Expr) {
	if obj := usedObject(info, x); isPackageVar(obj) {
		s.used[varID(obj)] = true
	}
}

// names is the use of a kind whose members are used by their names: the first
// argument of these functions or methods of the core. It is a constant, or runs
// over a list of constants, or is the parameter of a function that is called
// with one; or it is the name of a declared value itself, which uses nothing.
func names(kind string, funcs ...string) func(*defScan, callIn) {
	reaches := set(funcs...)
	return func(s *defScan, c callIn) {
		if c.fn.Pkg().Path() != s.paths.core || !reaches[c.fn.Name()] || len(c.call.Args) == 0 {
			return
		}
		x := c.call.Args[0]
		if list, ok := s.constants(c.in.info, x); ok {
			for _, name := range list {
				s.nameUses = append(s.nameUses, nameUse{kind, name, c.where, s.support(c.in.path)})
			}
			return
		}
		if obj := usedObject(c.in.info, x); obj != nil {
			if to, ok := s.params[obj]; ok {
				s.handsOn[to] = append(s.handsOn[to], kind)
				return
			}
		}
		if sel, ok := ast.Unparen(x).(*ast.SelectorExpr); ok && sel.Sel.Name == "Name" {
			if tv, ok := c.in.info.Types[sel.X]; ok && namedPath(tv.Type) == s.paths.decl+"."+registryOf(kind).value {
				return
			}
		}
		if !s.support(c.in.path) {
			s.bad("%s: the %s given to %s is not a constant nor one of a list of constants, so it cannot be held against its declaration",
				c.where, kind, c.fn.Name())
		}
	}
}

func registryOf(kind string) *registry {
	for _, r := range registries {
		if r.kind == kind {
			return r
		}
	}
	return nil
}

// nameUse is a use of a member by its name. support: in the test support, where
// it counts only for what the test support declares.
type nameUse struct {
	kind, name, where string
	support           bool
}

func (s *defScan) support(path string) bool { return classify(s.module, path).kind == kindTestSupport }

// parameter is a function's parameter by its index.
type parameter struct {
	fn string
	i  int
}

// bindings notes what the variables of a file stand for: the parameters of its
// functions, what a range runs over, and the values of package-level variables.
func (s *defScan) bindings(p *typedPackage, f *ast.File) {
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			fn, ok := p.info.Defs[d.Name].(*types.Func)
			if !ok {
				continue
			}
			params := fn.Type().(*types.Signature).Params()
			for i := range params.Len() {
				s.params[params.At(i)] = parameter{fn.FullName(), i}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok && len(vs.Values) == len(vs.Names) {
					for i, v := range vs.Values {
						if obj := p.info.Defs[vs.Names[i]]; isPackageVar(obj) {
							s.values[obj] = v
						}
					}
				}
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if r, ok := n.(*ast.RangeStmt); ok && r.Value != nil {
			if id, ok := r.Value.(*ast.Ident); ok && p.info.Defs[id] != nil {
				s.runsOver[p.info.Defs[id]] = r.X
			}
		}
		return true
	})
}

// constants are the texts x can be: its own constant value, or, when x runs over
// a list, those of the list.
func (s *defScan) constants(info *types.Info, x ast.Expr) ([]string, bool) {
	if v, ok := constString(info, x); ok {
		return []string{v}, true
	}
	obj := usedObject(info, x)
	if obj == nil || s.runsOver[obj] == nil {
		return nil, false
	}
	list := ast.Unparen(s.runsOver[obj])
	if over := usedObject(info, list); isPackageVar(over) && s.values[over] != nil {
		list = ast.Unparen(s.values[over])
	}
	lit, ok := list.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	var out []string
	for _, el := range lit.Elts {
		v, ok := constString(info, el)
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

// handed notes the constant texts given to a function of the program, which may
// hand them on to where a member is used.
func (s *defScan) handed(c callIn) {
	if from := c.fn.Pkg().Path(); from != s.module && !strings.HasPrefix(from, s.module+"/") {
		return
	}
	for i, a := range c.call.Args {
		if v, ok := constString(c.in.info, a); ok {
			at := parameter{c.fn.FullName(), i}
			s.handedTo[at] = append(s.handedTo[at], nameUse{name: v, where: c.where, support: s.support(c.in.path)})
		}
	}
}

// uses are all the uses by name, those handed on included.
func (s *defScan) uses() []nameUse {
	out := s.nameUses
	for to, kinds := range s.handsOn {
		for _, kind := range kinds {
			for _, u := range s.handedTo[to] {
				u.kind = kind
				out = append(out, u)
			}
		}
	}
	return out
}

// giveTo notes what an argument of a method of decl.Decl gives: a value written
// there, a package-level variable, what a function returns, or each of a list.
func (s *defScan) giveTo(where func(ast.Node) string, info *types.Info, x ast.Expr) {
	x = ast.Unparen(x)
	switch v := x.(type) {
	case *ast.CompositeLit:
		if tv, ok := info.Types[v]; ok {
			if _, list := tv.Type.Underlying().(*types.Slice); list {
				for _, el := range v.Elts {
					s.giveTo(where, info, el)
				}
				return
			}
		}
		s.given[where(v)] = true
		return
	case *ast.CallExpr:
		if fn := calleeFunc(info, v); fn != nil {
			s.given[fn.FullName()] = true
		}
		return
	}
	obj := usedObject(info, x)
	if isPackageVar(obj) {
		s.given[varID(obj)] = true
	} else if obj != nil && s.runsOver[obj] != nil {
		s.giveTo(where, info, s.runsOver[obj])
	}
}
