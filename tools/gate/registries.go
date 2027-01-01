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
	kindKey      = "settings key"
	kindCode     = "event code"
	kindOp       = "operation"
	kindTool     = "tool"
	kindCommand  = "command"
	kindTable    = "table"
	kindLimit    = "limit"
	kindFormat   = "format"
	kindHook     = "hook event"
	kindService  = "kind of service"
	kindChange   = "kind of change"
	kindVersion  = "kind of version"
	kindWay      = "delivery way"
	kindCapable  = "capability"
	kindExtCap   = "extension capability"
	kindEnvelope = "protocol type"
	kindItem     = "item kind"
	kindRefusal  = "protocol error"
	kindPattern  = "pattern"
	kindFixed    = "fixed value"
)

type registry struct {
	kind   string         // what a problem calls a member
	many   string         // and the step's note many of them
	name   *regexp.Regexp // the form of a member's name
	nameIs string         // and the words for it

	// give is the method of decl.Decl a member is given to. A member is made by
	// a function that makes says yes to and bound to a package-level variable,
	// with options of the same package (Doc, Reserved, Shared); or it is a value
	// of the decl package's type value; with neither, give takes its name. A
	// kind without give is declared by a mark at its constant (fixed.go).
	give  string
	makes func(s *defScan, fn *types.Func) bool
	pkg   func(s *defScan) string // the package of makes
	value string

	doc  bool                        // it needs a text in Doc, or in the comment that marks it
	more func(s *defScan, m written) // further checks of a member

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
			makes: makesCode, pkg: func(s *defScan) string { return s.paths.events }, more: checkCode,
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
		{kind: kindChange, many: "kinds of change", name: wordNamePattern, nameIs: "a lowercase name", give: "ChangeKind", value: "ChangeKind", doc: true,
			more: checkChange, use: registersChange, unused: "is never registered with Changes().Register outside the tests"},
		{kind: kindService, many: "kinds of service", name: wordNamePattern, nameIs: "a lowercase name", give: "ServiceKind", value: "ServiceKind", doc: true},
		{kind: kindVersion, many: "kinds of version", name: wordNamePattern, nameIs: "a lowercase name", give: "VersionKind", value: "VersionKind", doc: true,
			more: needsText("Program", "Back")},
		{kind: kindWay, many: "delivery ways", name: wordNamePattern, nameIs: "a lowercase name", give: "DeliveryWay", value: "DeliveryWay", doc: true, more: needsText("Label", "Statement")},
		{kind: kindCapable, many: "capabilities", name: wordNamePattern, nameIs: "a lowercase name", give: "Capability", value: "Capability", doc: true},
		{kind: kindExtCap, many: "extension capabilities", name: wordNamePattern, nameIs: "a lowercase name", give: "ExtensionCapability", value: "ExtensionCapability", doc: true},
		{kind: kindEnvelope, many: "protocol types", name: wordNamePattern, nameIs: "a lowercase name", give: "ProtocolType", value: "ProtocolType", doc: true},
		{kind: kindItem, many: "item kinds", name: wordNamePattern, nameIs: "a lowercase name", give: "ItemKind", value: "ItemKind", doc: true},
		{kind: kindRefusal, many: "protocol errors", name: wordNamePattern, nameIs: "a lowercase name", give: "ProtocolError", value: "ProtocolError", doc: true},
		{kind: kindPattern, many: "patterns", name: wordNamePattern, nameIs: "a lowercase name", give: "Pattern", value: "Pattern", doc: true,
			more: readPattern}, // and judgePatterns
		{kind: kindFixed, many: "fixed values", name: wordNamePattern, nameIs: "a lowercase name", doc: true}, // judgeFixed looks at the uses
	}
}

// checkChange: a kind of change that is not there yet is marked so, and any other
// brings the operation of its name, which its registration serves.
func checkChange(s *defScan, v written) {
	if v.fields["Reserved"] != nil {
		v.of.reserved = true
		return
	}
	s.add(&definition{registry: registryOf(kindOp), name: v.of.name, where: v.of.where, pkg: v.of.pkg, heldBy: v.of.heldBy, hasDoc: true})
}

// registersChange is the use of a kind of change and of its operation: the value a
// module registers names it.
func registersChange(s *defScan, c callIn) {
	if c.fn.Name() != "Register" || c.fn.Pkg().Path() != s.paths.core || len(c.call.Args) != 1 {
		return
	}
	lit, ok := ast.Unparen(c.call.Args[0]).(*ast.CompositeLit)
	if !ok {
		return
	}
	name, ok := constString(c.in.info, literalFields(c.in.info, lit)["Name"])
	if !ok {
		if !s.support(c.in.path) {
			s.bad("%s: the name of the %s given to Register is not a constant, so it cannot be held against its declaration", c.where, kindChange)
		}
		return
	}
	for _, kind := range []string{kindChange, kindOp} {
		s.nameUses = append(s.nameUses, nameUse{kind, name, c.where, s.support(c.in.path)})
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
// argument of these functions or methods of the core.
func names(kind string, funcs ...string) func(*defScan, callIn) {
	reaches := set(funcs...)
	return func(s *defScan, c callIn) {
		if c.fn.Pkg().Path() == s.paths.core && reaches[c.fn.Name()] {
			s.usesName(kind, c, 0)
		}
	}
}

// usesName notes the use of a member by its name, the argument i of c. That is
// a constant, or runs over a list of constants, or is a parameter of the
// function the call stands in, whose own calls then name the member (handOn);
// or it is the Name of a declared value, which is a use of the member when the
// value is one package-level variable, and of none when it runs over them.
func (s *defScan) usesName(kind string, c callIn, i int) {
	info := c.in.info
	if i < len(c.call.Args) {
		x := ast.Unparen(c.call.Args[i])
		if list, ok := s.constants(info, x); ok {
			for _, name := range list {
				s.nameUses = append(s.nameUses, nameUse{kind, name, c.where, s.support(c.in.path)})
			}
			return
		}
		if at, ok := s.params[usedObject(info, x)]; ok {
			s.handsOn = append(s.handsOn, handing{at, kind})
			return
		}
		if sel, ok := x.(*ast.SelectorExpr); ok && sel.Sel.Name == "Name" &&
			namedPath(info.TypeOf(sel.X)) == s.paths.decl+"."+registryOf(kind).value {
			if v, ok := s.valueOf(usedObject(info, sel.X)); ok {
				if lit, ok := v.x.(*ast.CompositeLit); ok {
					if name, ok := constString(v.info, literalFields(v.info, lit)["Name"]); ok {
						s.nameUses = append(s.nameUses, nameUse{kind, name, c.where, s.support(c.in.path)})
					}
				}
			}
			return
		}
	}
	if !s.support(c.in.path) {
		s.bad("%s: the %s given to %s is not a constant nor one of a list of constants, so it cannot be held against its declaration",
			c.where, kind, c.fn.Name())
	}
}

// handOn follows the parameters that a function gives on as the name of a
// member, to every call of the function and from there on, through as many
// functions as there are.
func (s *defScan) handOn() {
	seen := map[handing]bool{}
	for len(s.handsOn) > 0 {
		h := s.handsOn[0]
		s.handsOn = s.handsOn[1:]
		if seen[h] {
			continue
		}
		seen[h] = true
		for _, c := range s.calls[h.at.fn] {
			s.usesName(h.kind, c, h.at.i)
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

// handing is a parameter that its function gives on as the name of a member.
type handing struct {
	at   parameter
	kind string
}

// value is what a package-level variable is given where it is declared, and
// span what the variable of a range runs over: the keys of it or the values.
type value struct {
	info *types.Info
	x    ast.Expr
}

type span struct {
	over ast.Expr
	keys bool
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
							s.values[varID(obj)] = value{p.info, ast.Unparen(v)}
						}
					}
				}
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if r, ok := n.(*ast.RangeStmt); ok {
			for _, v := range []struct {
				x    ast.Expr
				keys bool
			}{{r.Key, true}, {r.Value, false}} {
				if id, ok := v.x.(*ast.Ident); ok && p.info.Defs[id] != nil {
					s.runsOver[p.info.Defs[id]] = span{r.X, v.keys}
				}
			}
		}
		return true
	})
}

// valueOf is what a package-level variable of the program is given.
func (s *defScan) valueOf(obj types.Object) (value, bool) {
	if !isPackageVar(obj) {
		return value{}, false
	}
	v, ok := s.values[varID(obj)]
	return v, ok
}

// constants are the texts x can be: its own constant value, or, when x runs over
// a list or a map, those of its elements.
func (s *defScan) constants(info *types.Info, x ast.Expr) ([]string, bool) {
	if v, ok := constString(info, x); ok {
		return []string{v}, true
	}
	run, ok := s.runsOver[usedObject(info, x)]
	if !ok {
		return nil, false
	}
	list := value{info, ast.Unparen(run.over)}
	if v, ok := s.valueOf(usedObject(info, list.x)); ok {
		list = v
	}
	lit, ok := list.x.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	var out []string
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			el = kv.Value
			if run.keys {
				el = kv.Key
			}
		}
		v, ok := constString(list.info, el)
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

// giving is a call of a method of decl.Decl that takes members of a kind.
type giving struct {
	of    *registry
	where func(ast.Node) string
}

// give notes what an argument gives: a value written there, a package-level
// variable, what a function returns, or each of a list, also of one that a
// variable holds or that a range runs over.
func (s *defScan) give(g giving, info *types.Info, x ast.Expr) {
	x = ast.Unparen(x)
	switch v := x.(type) {
	case *ast.CompositeLit:
		if _, list := info.TypeOf(v).Underlying().(*types.Slice); list {
			for _, el := range v.Elts {
				s.give(g, info, el)
			}
			return
		}
		if len(v.Elts) == 0 {
			s.bad("%s: %s without a name", g.where(v), g.of.kind)
		}
		s.given[g.where(v)] = true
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
		if v, ok := s.valueOf(obj); ok && g.of.value != "" {
			s.give(g, v.info, v.x)
		}
	} else if run, ok := s.runsOver[obj]; ok {
		s.give(g, info, run.over)
	}
}
