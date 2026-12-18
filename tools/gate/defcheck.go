package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"regexp"
	"sort"
	"strings"
)

// The definitions step reads the program's declarations from its typed
// syntax: settings keys (the settings package's constructors), event codes
// (events.Define), operations, tools and commands (decl.Op, decl.Tool and
// decl.Command values), tables (Decl.Table) and the tables the migrations
// create (decl.Migration values). Each name must be a constant, well formed
// and declared once in the program; each key must be read and each code
// emitted somewhere outside the tests; tools and commands must call declared
// operations; every table a migration creates must be declared by the same
// package and the other way round. A code counts as emitted only when passed
// to an Emit or EmitTx of the events package or of the core, and a key or
// code counts as declared only when given to Decl.Key or Decl.Code or put in
// a list of keys or codes. What it cannot see is listed in
// the README.

var (
	keyNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
	wordNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	cmdNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9-]*( [a-z][a-z0-9-]*)*$`)
	// A table is created by CREATE TABLE in any of its forms (temporary,
	// virtual, in a named schema) or by renaming another table to it.
	createTable = regexp.MustCompile(`(?i)\bCREATE\s+(?:TEMP\s+|TEMPORARY\s+)?(?:VIRTUAL\s+)?TABLE\s+` +
		`(?:IF\s+NOT\s+EXISTS\s+)?(?:[A-Za-z_][A-Za-z0-9_]*\.)?["` + "`" + `]?([A-Za-z_][A-Za-z0-9_]*)`)
	renameTable = regexp.MustCompile(`(?i)\bALTER\s+TABLE\s+\S+\s+RENAME\s+TO\s+(?:[A-Za-z_][A-Za-z0-9_]*\.)?["` + "`" +
		`]?([A-Za-z_][A-Za-z0-9_]*)`)
)

// reservedAllowed says which declarations may be marked reserved (declared
// for a feature not built yet): only the per-service config folder key, the
// keys of one-shot runs and the timed triggers of rules.toml. No event code
// may be.
func reservedAllowed(kind, name string) bool {
	return kind == kindKey && (name == "folder.config_dir" || strings.HasPrefix(name, "runs.") || name == "rules.schedule")
}

const (
	kindKey     = "settings key"
	kindCode    = "event code"
	kindOp      = "operation"
	kindTool    = "tool"
	kindCommand = "command"
	kindTable   = "table"
)

// definition is one declared name.
type definition struct {
	kind, name, where, pkg string
	varAt                  string // the variable a key or code is bound to, as "pkgpath.name"
	doc                    bool
	reserved               bool
	shared                 bool
	op                     string // the operation a tool or command calls
}

type defScan struct {
	paths    struct{ settings, events, decl, core string }
	defs     map[string]*definition // by kind and position
	created  map[string][]string    // table -> positions of the migrations creating it, as "pkg|where"
	used     map[string]bool        // key and code variables read or emitted, as "pkgpath.name"
	given    map[string]bool        // key and code variables given to their declaration, as "pkgpath.name"
	problems map[string]bool
}

func stepDefinitions(e *env, r *report) {
	tm, err := loadTyped(e)
	if err != nil {
		r.fail("%v", err)
		return
	}
	problems, counts := checkDefinitions(e, tm)
	for _, p := range problems {
		r.fail("%s", p)
	}
	r.note("%s", counts)
}

// checkDefinitions returns the problems, sorted, and a line of counts.
func checkDefinitions(e *env, tm *typedModule) ([]string, string) {
	s := &defScan{defs: map[string]*definition{}, created: map[string][]string{}, used: map[string]bool{},
		given: map[string]bool{}, problems: map[string]bool{}}
	s.paths.settings = tm.module + "/internal/settings"
	s.paths.events = tm.module + "/internal/events"
	s.paths.decl = tm.module + "/internal/decl"
	s.paths.core = tm.module + "/internal/core"
	for _, run := range tm.runs {
		for _, p := range run {
			for _, f := range p.files {
				s.scanFile(e, tm, p, f)
			}
		}
	}
	s.judge()
	var out []string
	for p := range s.problems {
		out = append(out, p)
	}
	sort.Strings(out)
	n := map[string]int{}
	for _, d := range s.defs {
		n[d.kind]++
	}
	counts := fmt.Sprintf("%d settings keys, %d event codes, %d operations, %d tools, %d commands, %d tables declared",
		n[kindKey], n[kindCode], n[kindOp], n[kindTool], n[kindCommand], n[kindTable])
	return out, counts
}

func (s *defScan) bad(format string, a ...any) { s.problems[fmt.Sprintf(format, a...)] = true }

func (s *defScan) add(d *definition) {
	k := d.kind + "|" + d.where
	if s.defs[k] == nil {
		s.defs[k] = d
	}
}

// declKind says whether call declares a settings key or an event code.
func (s *defScan) declKind(info *types.Info, call *ast.CallExpr) string {
	fn := calleeFunc(info, call)
	if fn == nil || fn.Pkg() == nil {
		return ""
	}
	switch {
	case fn.Pkg().Path() == s.paths.events && fn.Name() == "Define":
		return kindCode
	case fn.Pkg().Path() == s.paths.settings && fn.Exported():
		sig, ok := fn.Type().(*types.Signature)
		if ok && sig.Recv() == nil && sig.Results().Len() == 1 &&
			namedPath(sig.Results().At(0).Type()) == s.paths.settings+".Key" {
			return kindKey
		}
	}
	return ""
}

// rootCall unwraps calls chained on a constructor's result, such as
// settings.String(...).DefaultFrom(...), down to the first call.
func rootCall(x ast.Expr) *ast.CallExpr {
	call, ok := ast.Unparen(x).(*ast.CallExpr)
	if !ok {
		return nil
	}
	if sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
		if inner := rootCall(sel.X); inner != nil {
			return inner
		}
	}
	return call
}

func (s *defScan) scanFile(e *env, tm *typedModule, p *typedPackage, f *ast.File) {
	info := p.info
	bound := map[*ast.CallExpr]bool{}
	// Keys and codes bound to package-level variables.
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range g.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Values) != len(vs.Names) {
				continue
			}
			for i, v := range vs.Values {
				call := rootCall(v)
				if call == nil {
					continue
				}
				kind := s.declKind(info, call)
				if kind == "" {
					continue
				}
				bound[call] = true
				if vs.Names[i].Name == "_" {
					s.bad("%s: %s bound to _; bind it to a variable so its uses can be found", tm.where(e, call.Pos()), kind)
					continue
				}
				s.declared(e, tm, p, call, kind, p.path+"."+vs.Names[i].Name)
			}
		}
	}
	for _, d := range f.Decls {
		_, inFunc := d.(*ast.FuncDecl)
		ast.Inspect(d, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				s.call(e, tm, p, x, inFunc, bound)
			case *ast.CompositeLit:
				s.literal(e, tm, p, x)
			}
			return true
		})
	}
}

// declared records the key or code that call declares.
func (s *defScan) declared(e *env, tm *typedModule, p *typedPackage, call *ast.CallExpr, kind, varAt string) {
	info := p.info
	where := tm.where(e, call.Pos())
	d := &definition{kind: kind, where: where, pkg: p.path, varAt: varAt}
	if len(call.Args) == 0 {
		return
	}
	name, ok := constString(info, call.Args[0])
	if !ok {
		s.bad("%s: the %s's name is not a constant", where, kind)
		return
	}
	d.name = name
	optPkg := s.paths.settings
	if kind == kindCode {
		optPkg = s.paths.events
		if len(call.Args) < 2 || info.Types[call.Args[1]].Value == nil {
			s.bad("%s: event code %q: the kind is not a constant", where, name)
		}
	}
	for _, a := range call.Args[1:] {
		oc, ok := ast.Unparen(a).(*ast.CallExpr)
		if !ok {
			continue
		}
		fn := calleeFunc(info, oc)
		switch {
		case isFunc(fn, optPkg, "Doc"):
			if len(oc.Args) == 1 {
				text, ok := constString(info, oc.Args[0])
				d.doc = !ok || strings.TrimSpace(text) != ""
			}
		case isFunc(fn, optPkg, "Reserved"):
			d.reserved = true
		case isFunc(fn, optPkg, "Shared"):
			d.shared = true
		}
	}
	s.add(d)
}

func (s *defScan) call(e *env, tm *typedModule, p *typedPackage, call *ast.CallExpr, inFunc bool, bound map[*ast.CallExpr]bool) {
	info := p.info
	if kind := s.declKind(info, call); kind != "" && !bound[call] {
		// The settings and events packages build keys and codes inside
		// their own functions; everyone else declares them at package
		// level.
		own := kind == kindKey && p.path == s.paths.settings || kind == kindCode && p.path == s.paths.events
		if !(own && inFunc) {
			s.bad("%s: %s declared outside a package-level variable; declare it at package level so its uses can be found",
				tm.where(e, call.Pos()), kind)
		}
	}
	fn := calleeFunc(info, call)
	if fn == nil {
		return
	}
	sel, isSel := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	switch {
	case isSel && (fn.Name() == "Get" || fn.Name() == "For" || p.path == s.paths.settings && isMethod(fn)):
		// A key is read through Get or For; the settings package also
		// reads its own key through its other methods.
		if obj := usedObject(info, sel.X); isPackageVar(obj) {
			s.used[varID(obj)] = true
		}
	case (fn.Name() == "Emit" || fn.Name() == "EmitTx") && (fn.Pkg().Path() == s.paths.events ||
		fn.Pkg().Path() == s.paths.core || strings.HasPrefix(fn.Pkg().Path(), s.paths.core+"/")):
		// Only the events store's emitting methods and the core's own
		// emitting functions or methods (its sub-packages' included) count,
		// not anything named Emit.
		for _, a := range call.Args {
			if obj := usedObject(info, a); isPackageVar(obj) {
				s.used[varID(obj)] = true
			}
		}
	case (isFunc(fn, s.paths.decl, "Key") || isFunc(fn, s.paths.decl, "Code")) && isMethod(fn):
		for _, a := range call.Args {
			if obj := usedObject(info, a); isPackageVar(obj) {
				s.given[varID(obj)] = true
			}
		}
	case isFunc(fn, s.paths.decl, "Table") && isMethod(fn):
		for _, a := range call.Args {
			where := tm.where(e, a.Pos())
			name, ok := constString(info, a)
			if !ok {
				s.bad("%s: the table's name is not a constant", where)
				continue
			}
			s.add(&definition{kind: kindTable, name: name, where: where, pkg: p.path})
		}
	}
}

func isMethod(fn *types.Func) bool {
	sig, ok := fn.Type().(*types.Signature)
	return ok && sig.Recv() != nil
}

// varID names a package-level variable the same way whether it is seen in
// its own package or through another package's import.
func varID(obj types.Object) string { return obj.Pkg().Path() + "." + obj.Name() }

func isPackageVar(obj types.Object) bool {
	v, ok := obj.(*types.Var)
	return ok && v.Pkg() != nil && v.Parent() == v.Pkg().Scope()
}

// literal records the operation, tool, command or migration a composite
// literal declares.
func (s *defScan) literal(e *env, tm *typedModule, p *typedPackage, lit *ast.CompositeLit) {
	info := p.info
	tv, ok := info.Types[lit]
	if !ok {
		return
	}
	if sl, ok := tv.Type.Underlying().(*types.Slice); ok {
		// A list of keys or codes, such as the one a module gives to
		// Decl.Key or a package returns for it, declares its elements.
		if el := namedPath(sl.Elem()); el == s.paths.decl+".Key" || el == s.paths.decl+".Code" ||
			el == s.paths.events+".Code" || el == s.paths.settings+".Key" {
			for _, x := range lit.Elts {
				if obj := usedObject(info, x); isPackageVar(obj) {
					s.given[varID(obj)] = true
				}
			}
		}
		return
	}
	var kind string
	switch namedPath(tv.Type) {
	case s.paths.decl + ".Op":
		kind = kindOp
	case s.paths.decl + ".Tool":
		kind = kindTool
	case s.paths.decl + ".Command":
		kind = kindCommand
	case s.paths.decl + ".Migration":
		s.migration(e, tm, p, lit)
		return
	default:
		return
	}
	fields := literalFields(info, lit)
	where := tm.where(e, lit.Pos())
	d := &definition{kind: kind, where: where, pkg: p.path}
	nameX, ok := fields["Name"]
	if !ok {
		s.bad("%s: %s without a name", where, kind)
		return
	}
	if d.name, ok = constString(info, nameX); !ok {
		s.bad("%s: the %s's name is not a constant", where, kind)
		return
	}
	switch kind {
	case kindOp:
		if k, ok := fields["Kind"]; !ok || info.Types[k].Value == nil {
			s.bad("%s: operation %q: no constant kind", where, d.name)
		} else if !namedConstant(info.Types[k]) {
			s.bad("%s: operation %q: the kind %s is none of the declared operation kinds", where, d.name, info.Types[k].Value)
		}
	case kindTool:
		desc, ok := constString(info, fields["Description"])
		if fields["Description"] == nil || ok && !oneSentence(desc) {
			s.bad("%s: tool %q: the description must be one sentence starting with a capital letter", where, d.name)
		}
		if op, ok := constString(info, fields["Op"]); fields["Op"] == nil || ok && op == "" {
			s.bad("%s: tool %q calls no operation", where, d.name)
		}
	}
	if x := fields["Op"]; x != nil {
		if d.op, ok = constString(info, x); !ok {
			s.bad("%s: %s %q: the operation's name is not a constant", where, kind, d.name)
		}
	}
	s.add(d)
}

func (s *defScan) migration(e *env, tm *typedModule, p *typedPackage, lit *ast.CompositeLit) {
	x := literalFields(p.info, lit)["SQL"]
	if x == nil {
		return
	}
	where := tm.where(e, lit.Pos())
	sql, ok := constString(p.info, x)
	if !ok {
		s.bad("%s: a migration's SQL is not a constant, so the tables it creates cannot be checked", where)
		return
	}
	for _, m := range append(createTable.FindAllStringSubmatch(sql, -1), renameTable.FindAllStringSubmatch(sql, -1)...) {
		entry := p.path + "|" + where
		if !contains(s.created[m[1]], entry) {
			s.created[m[1]] = append(s.created[m[1]], entry)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// literalFields maps a struct literal's field names to their values, keyed
// or positional.
func literalFields(info *types.Info, lit *ast.CompositeLit) map[string]ast.Expr {
	out := map[string]ast.Expr{}
	st, _ := info.Types[lit].Type.Underlying().(*types.Struct)
	for i, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok {
				out[id.Name] = kv.Value
			}
			continue
		}
		if st != nil && i < st.NumFields() {
			out[st.Field(i).Name()] = el
		}
	}
	return out
}

// namedConstant reports whether a constant value equals one of the
// constants its named type's package declares of that type, such as an
// operation kind that is one of decl's kinds and not 0.
func namedConstant(tv types.TypeAndValue) bool {
	n, ok := types.Unalias(tv.Type).(*types.Named)
	if !ok || n.Obj().Pkg() == nil || tv.Value == nil {
		return false
	}
	scope := n.Obj().Pkg().Scope()
	for _, name := range scope.Names() {
		c, ok := scope.Lookup(name).(*types.Const)
		if ok && types.Identical(c.Type(), n) && constant.Compare(c.Val(), token.EQL, tv.Value) {
			return true
		}
	}
	return false
}

func oneSentence(s string) bool {
	if s == "" || s[0] < 'A' || s[0] > 'Z' || !strings.HasSuffix(s, ".") {
		return false
	}
	inner := strings.TrimSuffix(s, ".")
	return !strings.Contains(inner, ". ") && !strings.Contains(inner, "? ") && !strings.Contains(inner, "! ")
}

// judge applies the rules to everything collected.
func (s *defScan) judge() {
	byName := map[string][]*definition{}
	ops := map[string]bool{}
	tables := map[string][]*definition{}
	for _, d := range s.defs {
		byName[d.kind+"|"+d.name] = append(byName[d.kind+"|"+d.name], d)
		switch d.kind {
		case kindOp:
			ops[d.name] = true
		case kindTable:
			tables[d.name] = append(tables[d.name], d)
		}
	}
	for _, list := range byName {
		if len(list) > 1 {
			sort.Slice(list, func(i, j int) bool { return list[i].where < list[j].where })
			for _, d := range list[1:] {
				s.bad("%s: %s %q is declared again (first at %s)", d.where, d.kind, d.name, list[0].where)
			}
		}
	}
	for _, d := range s.defs {
		s.judgeOne(d, ops)
	}
	for name, at := range s.created {
		pkgs := map[string]bool{}
		for _, entry := range at {
			pkgs[strings.SplitN(entry, "|", 2)[0]] = true
		}
		if len(pkgs) > 1 {
			s.bad("table %q is created by the migrations of more than one package: %s", name, strings.Join(sortedKeys(pkgs), ", "))
		}
		for pkg := range pkgs {
			declared := false
			for _, d := range tables[name] {
				declared = declared || d.pkg == pkg
			}
			if !declared {
				s.bad("%s: a migration creates table %q, and %s does not declare it with Table", wherePart(at, pkg), name, pkg)
			}
		}
	}
	for name, list := range tables {
		for _, d := range list {
			if !contains(packagesOf(s.created[name]), d.pkg) {
				s.bad("%s: table %q is declared, and no migration of %s creates it", d.where, name, d.pkg)
			}
		}
	}
}

func (s *defScan) judgeOne(d *definition, ops map[string]bool) {
	switch d.kind {
	case kindKey, kindCode:
		pattern, what := keyNamePattern, "a dotted lowercase name"
		if d.kind == kindCode {
			pattern, what = wordNamePattern, "a lowercase name"
		}
		if !pattern.MatchString(d.name) {
			s.bad("%s: %s %q is not %s", d.where, d.kind, d.name, what)
		}
		if !d.doc {
			s.bad("%s: %s %q has no Doc text", d.where, d.kind, d.name)
		}
		if d.reserved && !reservedAllowed(d.kind, d.name) {
			s.bad("%s: %s %q is marked reserved; only folder.config_dir, the runs.* keys and rules.schedule may be", d.where, d.kind, d.name)
		}
		if !s.given[d.varAt] {
			s.bad("%s: %s %q is never given to its declaration with Decl.%s, so the program does not know it",
				d.where, d.kind, d.name, map[string]string{kindKey: "Key", kindCode: "Code"}[d.kind])
		}
		if !d.reserved && !s.used[d.varAt] {
			if d.kind == kindKey {
				s.bad("%s: settings key %q is never read with Get or For outside the tests", d.where, d.name)
			} else {
				s.bad("%s: event code %q is never passed to the events store's or the core's Emit outside the tests", d.where, d.name)
			}
		}
		if d.kind == kindCode {
			inEvents := d.pkg == s.paths.events
			if d.shared && !inEvents {
				s.bad("%s: event code %q is marked shared; a shared code is defined in the events package", d.where, d.name)
			}
			if inEvents && !d.shared {
				s.bad("%s: event code %q is defined in the events package without being marked shared; "+
					"a code one module emits is defined by that module", d.where, d.name)
			}
		}
	case kindOp, kindTool:
		if !wordNamePattern.MatchString(d.name) {
			s.bad("%s: %s %q is not a lowercase name", d.where, d.kind, d.name)
		}
	case kindCommand:
		if !cmdNamePattern.MatchString(d.name) {
			s.bad("%s: command %q is not lowercase words", d.where, d.name)
		}
	case kindTable:
		if !wordNamePattern.MatchString(d.name) {
			s.bad("%s: table %q is not a lowercase name", d.where, d.name)
		}
	}
	if d.op != "" && !ops[d.op] {
		s.bad("%s: %s %q calls operation %q, which is not declared", d.where, d.kind, d.name, d.op)
	}
}

func packagesOf(entries []string) []string {
	var out []string
	for _, e := range entries {
		out = append(out, strings.SplitN(e, "|", 2)[0])
	}
	return out
}

func wherePart(entries []string, pkg string) string {
	for _, e := range entries {
		parts := strings.SplitN(e, "|", 2)
		if parts[0] == pkg {
			return parts[1]
		}
	}
	return pkg
}
