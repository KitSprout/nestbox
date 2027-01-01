package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// The definitions step reads the program's declarations from its typed
// syntax, one kind after the other as the table of registries.go lists them:
// how a member is declared, given to the program and used. Each name must be a
// constant, well formed and declared once in the program; each member must be
// given to its declaration, and used outside the tests where its kind has a use;
// tools and commands must call declared operations; every table a migration
// creates must be declared by the same package and the other way round. The
// fixed values are marked at their constants (fixed.go). It also holds the core's
// contributors, and who asks the keeper itself, against their tables
// (contributors.go, keeperasks.go). What it cannot see is
// listed in the README.

var (
	keyNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
	wordNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	cmdNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9-]*( [a-z][a-z0-9-]*)*$`)
	hookNamePattern = regexp.MustCompile(`^([A-Z][a-z]+)+$`)
	// A table is created by CREATE TABLE in any of its forms (temporary,
	// virtual, in a named schema) or by renaming another table to it.
	createTable = regexp.MustCompile(`(?i)\bCREATE\s+(?:TEMP\s+|TEMPORARY\s+)?(?:VIRTUAL\s+)?TABLE\s+` +
		`(?:IF\s+NOT\s+EXISTS\s+)?(?:[A-Za-z_][A-Za-z0-9_]*\.)?["` + "`" + `]?([A-Za-z_][A-Za-z0-9_]*)`)
	renameTable = regexp.MustCompile(`(?i)\bALTER\s+TABLE\s+\S+\s+RENAME\s+TO\s+(?:[A-Za-z_][A-Za-z0-9_]*\.)?["` + "`" +
		`]?([A-Za-z_][A-Za-z0-9_]*)`)
	// renamedAway is the name a table loses by that.
	renamedAway = regexp.MustCompile(`(?i)\bALTER\s+TABLE\s+([A-Za-z_][A-Za-z0-9_]*)\s+RENAME\s+TO\b`)
	dropTable   = regexp.MustCompile(`(?i)\bDROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_]*)`)
)

// reservedAllowed says which declarations may be marked reserved (declared
// for a feature not built yet): only the per-service config folder key, the
// keys of one-shot runs, of the summaries and of who starts Nestbox with the
// computer, and the timed triggers of rules.toml, and the kinds of change of the
// runs and the triggers. No event code may be.
func reservedAllowed(kind, name string) bool {
	if kind == kindChange {
		return name == "run" || name == "schedule"
	}
	return kind == kindKey && (name == "folder.config_dir" || name == "provider.start_at_boot" || name == "rules.schedule" ||
		strings.HasPrefix(name, "runs.") || strings.HasPrefix(name, "summaries."))
}

// definition is one declared name.
type definition struct {
	*registry
	name, where, pkg string
	heldBy           string // the variable it is bound to or in, or the function that makes it, as "pkgpath.name"
	hasDoc           bool
	reserved         bool
	shared           bool
	op               string // the operation a tool or command calls

	// Of a fixed value: the constants or the variable that hold it, as
	// "pkgpath.name", and what it is, in words.
	holds []string
	value string
}

type defScan struct {
	module   string
	paths    struct{ settings, events, decl, core string }
	defs     map[string]*definition // by kind and position
	created  map[string][]string    // table -> positions of the migrations creating it, as "pkg|where"
	used     map[string]bool        // key and code variables read or emitted, as "pkgpath.name"
	given    map[string]bool        // what was given to a declaration: a variable or function as "pkgpath.name", a value by its position
	problems map[string]bool
	consts   map[string]constantAt // the package-level constants and variables whose value can be read, by "pkgpath.name"
	uses     map[string]bool       // the package-level constants and variables used outside the tests, the same way

	// What one platform's files hold; it is noted anew for each.
	calls    map[string][]callIn        // the calls of the program's functions, by the function
	params   map[types.Object]parameter // the parameters of the program's functions
	values   map[string]value           // the values of package-level variables, by "pkgpath.name"
	runsOver map[types.Object]span      // what the variables of a range run over
	handsOn  []handing                  // the parameters to follow

	nameUses []nameUse // the uses of members by their names

	patterns []claudePattern // what the patterns say tells them (claudetexts.go)
	written  []writtenText   // the texts and JSON names of the program
}

func stepDefinitions(e *env, r *report) {
	tm, err := loadTyped(e)
	if err != nil {
		r.fail("%v", err)
		return
	}
	problems, counts := checkDefinitions(e, tm)
	missing, contributors := checkContributors(e, tm)
	asks, askers := checkKeeperAsks(e, tm)
	reads, readers := checkExtReaders(e, tm)
	for _, p := range slices.Concat(problems, missing, asks, reads, checkSwitchPoints(e, tm, defaultSwitchPoints)) {
		r.fail("%s", p)
	}
	r.note("%s; %d contributors of the core; %d packages ask the keeper itself; %d go to the extensions' files themselves", counts, contributors, askers, readers)
}

// checkDefinitions returns the problems, sorted, and a line of counts.
func checkDefinitions(e *env, tm *typedModule) ([]string, string) {
	s := scanDefinitions(e, tm)
	s.judge()
	s.judgeFixed(defaultTwice, !e.partial)
	s.judgePatterns()
	var out []string
	for p := range s.problems {
		out = append(out, p)
	}
	sort.Strings(out)
	n := map[*registry]int{}
	for _, d := range s.defs {
		n[d.registry]++
	}
	var counts []string
	for _, r := range registries {
		counts = append(counts, fmt.Sprintf("%d %s", n[r], r.many))
	}
	return out, strings.Join(counts, ", ") + " declared"
}

// scanDefinitions reads what the program declares and uses.
func scanDefinitions(e *env, tm *typedModule) *defScan {
	s := &defScan{module: tm.module, defs: map[string]*definition{}, created: map[string][]string{}, used: map[string]bool{},
		given: map[string]bool{}, problems: map[string]bool{}, consts: map[string]constantAt{}, uses: map[string]bool{}}
	s.paths.settings = tm.module + "/internal/settings"
	s.paths.events = tm.module + "/internal/events"
	s.paths.decl = tm.module + "/internal/decl"
	s.paths.core = tm.module + "/internal/core"
	for _, run := range tm.runs {
		s.calls, s.values = map[string][]callIn{}, map[string]value{}
		s.params, s.runsOver = map[types.Object]parameter{}, map[types.Object]span{}
		for _, p := range run {
			for _, f := range p.files {
				s.bindings(p, f)
			}
		}
		for _, p := range run {
			for _, f := range p.files {
				s.scanFile(e, tm, p, f)
				s.fixed(e, tm, p, f)
				s.texts(e, tm, p, f)
			}
		}
		s.handOn()
	}
	return s
}

func (s *defScan) bad(format string, a ...any) { s.problems[fmt.Sprintf(format, a...)] = true }

func (s *defScan) add(d *definition) {
	k := d.kind + "|" + d.where
	if s.defs[k] == nil {
		s.defs[k] = d
	}
}

// made says which kind of member call makes, such as a settings key; nil: none.
func (s *defScan) made(info *types.Info, call *ast.CallExpr) *registry {
	fn := calleeFunc(info, call)
	if fn == nil || fn.Pkg() == nil {
		return nil
	}
	for _, r := range registries {
		if r.makes != nil && r.makes(s, fn) {
			return r
		}
	}
	return nil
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
	// Members made by a function and bound to package-level variables.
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
				r := s.made(info, call)
				if r == nil {
					continue
				}
				bound[call] = true
				if vs.Names[i].Name == "_" {
					s.bad("%s: %s bound to _; bind it to a variable so its uses can be found", tm.where(e, call.Pos()), r.kind)
					continue
				}
				s.declared(e, tm, p, call, r, p.path+"."+vs.Names[i].Name)
			}
		}
	}
	scan := func(n ast.Node, heldBy string, inFunc bool) {
		ast.Inspect(n, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				s.call(e, tm, p, x, inFunc, bound)
			case *ast.CompositeLit:
				s.literal(e, tm, p, x, heldBy)
			}
			return true
		})
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			heldBy := ""
			if fn, ok := info.Defs[d.Name].(*types.Func); ok {
				heldBy = fn.FullName()
			}
			scan(d, heldBy, true)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Values) != len(vs.Names) {
					scan(spec, "", false)
					continue
				}
				for i, v := range vs.Values {
					scan(v, p.path+"."+vs.Names[i].Name, false)
				}
			}
		}
	}
}

// declared records the member of r that call makes.
func (s *defScan) declared(e *env, tm *typedModule, p *typedPackage, call *ast.CallExpr, r *registry, heldBy string) {
	info := p.info
	where := tm.where(e, call.Pos())
	d := &definition{registry: r, where: where, pkg: p.path, heldBy: heldBy}
	if len(call.Args) == 0 {
		return
	}
	name, ok := constString(info, call.Args[0])
	if !ok {
		s.bad("%s: the %s's name is not a constant", where, r.kind)
		return
	}
	d.name = name
	options := r.pkg(s)
	for _, a := range call.Args[1:] {
		oc, ok := ast.Unparen(a).(*ast.CallExpr)
		if !ok {
			continue
		}
		fn := calleeFunc(info, oc)
		switch {
		case isFunc(fn, options, "Doc"):
			if len(oc.Args) == 1 {
				d.hasDoc = isText(info, oc.Args[0])
			}
		case isFunc(fn, options, "Reserved"):
			d.reserved = true
		case isFunc(fn, options, "Shared"):
			d.shared = true
		}
	}
	if r.more != nil {
		r.more(s, written{in: p, of: d, args: call.Args})
	}
	s.add(d)
}

// isText says whether x is a text that is not empty, as far as can be seen.
func isText(info *types.Info, x ast.Expr) bool {
	text, ok := constString(info, x)
	return !ok || strings.TrimSpace(text) != ""
}

func (s *defScan) call(e *env, tm *typedModule, p *typedPackage, call *ast.CallExpr, inFunc bool, bound map[*ast.CallExpr]bool) {
	info := p.info
	if r := s.made(info, call); r != nil && !bound[call] {
		// The settings and events packages build keys and codes inside
		// their own functions; everyone else declares them at package
		// level.
		if !(p.path == r.pkg(s) && inFunc) {
			s.bad("%s: %s declared outside a package-level variable; declare it at package level so its uses can be found",
				tm.where(e, call.Pos()), r.kind)
		}
	}
	fn := calleeFunc(info, call)
	if fn == nil || fn.Pkg() == nil {
		return
	}
	c := callIn{in: p, call: call, fn: fn, where: tm.where(e, call.Pos())}
	s.calls[fn.Origin().FullName()] = append(s.calls[fn.Origin().FullName()], c)
	for _, r := range registries {
		if r.use != nil {
			r.use(s, c)
		}
		if !isFunc(fn, s.paths.decl, r.give) || !isMethod(fn) {
			continue
		}
		for _, a := range call.Args {
			if r.makes != nil || r.value != "" {
				s.give(giving{r, func(n ast.Node) string { return tm.where(e, n.Pos()) }}, info, a)
				continue
			}
			where := tm.where(e, a.Pos())
			name, ok := constString(info, a)
			if !ok {
				s.bad("%s: the %s's name is not a constant", where, r.kind)
				continue
			}
			s.given[where] = true
			s.add(&definition{registry: r, name: name, where: where, pkg: p.path})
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

// written is a member as its declaration writes it: the fields of a value or the
// arguments of the function that makes it.
type written struct {
	in     *typedPackage
	of     *definition
	fields map[string]ast.Expr
	args   []ast.Expr
}

// literal records the member or migration a composite literal declares. One
// without any field declares nothing: it is what a lookup answers when it finds
// nothing.
func (s *defScan) literal(e *env, tm *typedModule, p *typedPackage, lit *ast.CompositeLit, heldBy string) {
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
	of := namedPath(tv.Type)
	if of == s.paths.decl+".Migration" {
		s.migration(e, tm, p, lit)
		return
	}
	i := slices.IndexFunc(registries, func(r *registry) bool { return r.value != "" && of == s.paths.decl+"."+r.value })
	if i < 0 || len(lit.Elts) == 0 {
		return
	}
	r := registries[i]
	fields := literalFields(info, lit)
	where := tm.where(e, lit.Pos())
	d := &definition{registry: r, where: where, pkg: p.path, heldBy: heldBy}
	nameX, ok := fields["Name"]
	if !ok {
		s.bad("%s: %s without a name", where, r.kind)
		return
	}
	if d.name, ok = constString(info, nameX); !ok {
		s.bad("%s: the %s's name is not a constant", where, r.kind)
		return
	}
	d.hasDoc = fields["Doc"] != nil && isText(info, fields["Doc"])
	if r.more != nil {
		r.more(s, written{in: p, of: d, fields: fields})
	}
	if x := fields["Op"]; x != nil {
		if d.op, ok = constString(info, x); !ok {
			s.bad("%s: %s %q: the operation's name is not a constant", where, r.kind, d.name)
		}
	}
	s.add(d)
}

// checkCode: an event code has a constant kind, and is defined in the events
// package when it is shared, and only then.
func checkCode(s *defScan, v written) {
	if len(v.args) < 2 || v.in.info.Types[v.args[1]].Value == nil {
		s.bad("%s: event code %q: the kind is not a constant", v.of.where, v.of.name)
	}
	inEvents := v.in.path == s.paths.events
	if v.of.shared && !inEvents {
		s.bad("%s: event code %q is marked shared; a shared code is defined in the events package", v.of.where, v.of.name)
	}
	if inEvents && !v.of.shared {
		s.bad("%s: event code %q is defined in the events package without being marked shared; "+
			"a code one module emits is defined by that module", v.of.where, v.of.name)
	}
}

func checkOp(s *defScan, v written) {
	info := v.in.info
	if k, ok := v.fields["Kind"]; !ok || info.Types[k].Value == nil {
		s.bad("%s: operation %q: no constant kind", v.of.where, v.of.name)
	} else if !namedConstant(info.Types[k]) {
		s.bad("%s: operation %q: the kind %s is none of the declared operation kinds", v.of.where, v.of.name, info.Types[k].Value)
	}
}

func checkTool(s *defScan, v written) {
	info := v.in.info
	desc, ok := constString(info, v.fields["Description"])
	if v.fields["Description"] == nil || ok && !oneSentence(desc) {
		s.bad("%s: tool %q: the description must be one sentence starting with a capital letter", v.of.where, v.of.name)
	}
	if op, ok := constString(info, v.fields["Op"]); v.fields["Op"] == nil || ok && op == "" {
		s.bad("%s: tool %q calls no operation", v.of.where, v.of.name)
	}
}

// needsText: a member has a text in each of these fields, as a delivery way, which is
// shown by its label and confirmed with its statement, or a kind of version, which
// the texts call by its program and which says what it goes back to.
func needsText(fields ...string) func(*defScan, written) {
	return func(s *defScan, v written) {
		for _, field := range fields {
			if text, ok := constString(v.in.info, v.fields[field]); v.fields[field] == nil || ok && text == "" {
				s.bad("%s: %s %q has no %s", v.of.where, v.of.registry.kind, v.of.name, field)
			}
		}
	}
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
	// A table that the migration makes and renames within itself is none
	// afterwards: a table is rebuilt in this way.
	renamedAt := map[string]int{}
	for _, at := range renamedAway.FindAllStringSubmatchIndex(sql, -1) {
		renamedAt[sql[at[2]:at[3]]] = at[0]
	}
	made := append(createTable.FindAllStringSubmatchIndex(sql, -1), renameTable.FindAllStringSubmatchIndex(sql, -1)...)
	// One that an earlier migration of the package made and this one drops is gone. The
	// migrations stand in their order.
	for _, at := range dropTable.FindAllStringSubmatchIndex(sql, -1) {
		name := sql[at[2]:at[3]]
		s.created[name] = slices.DeleteFunc(s.created[name], func(entry string) bool { return strings.HasPrefix(entry, p.path+"|") })
		if len(s.created[name]) == 0 {
			delete(s.created, name)
		}
	}
	for _, at := range made {
		name := sql[at[2]:at[3]]
		if later, ok := renamedAt[name]; ok && at[0] < later {
			continue
		}
		entry := p.path + "|" + where
		if !contains(s.created[name], entry) {
			s.created[name] = append(s.created[name], entry)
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
	byUse := map[string]bool{}
	for _, u := range s.nameUses {
		list := byName[u.kind+"|"+u.name]
		if len(list) == 0 {
			s.bad("%s: %s %q is used, and is not declared", u.where, u.kind, u.name)
		}
		for _, d := range list {
			if !u.support || s.support(d.pkg) {
				byUse[d.kind+"|"+d.where] = true
			}
		}
	}
	for _, d := range s.defs {
		s.judgeOne(d, ops, byUse[d.kind+"|"+d.where] || s.used[d.heldBy])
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

func (s *defScan) judgeOne(d *definition, ops map[string]bool, used bool) {
	if !d.registry.name.MatchString(d.name) {
		s.bad("%s: %s %q is not %s", d.where, d.kind, d.name, d.nameIs)
	}
	if d.doc && !d.hasDoc {
		text := "Doc text"
		if d.give == "" {
			text = "comment that says what it is"
		}
		s.bad("%s: %s %q has no %s", d.where, d.kind, d.name, text)
	}
	if d.reserved && !reservedAllowed(d.kind, d.name) {
		s.bad("%s: %s %q is marked reserved; only folder.config_dir, provider.start_at_boot, the runs.* and summaries.* keys, rules.schedule and the kinds of change run and schedule may be", d.where, d.kind, d.name)
	}
	if d.give != "" && !s.given[d.where] && !s.given[d.heldBy] {
		s.bad("%s: %s %q is never given to its declaration with Decl.%s, so the program does not know it", d.where, d.kind, d.name, d.give)
	}
	if d.unused != "" && !d.reserved && !used {
		s.bad("%s: %s %q %s", d.where, d.kind, d.name, d.unused)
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
