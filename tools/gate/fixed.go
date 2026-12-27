package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The fixed values: limits, waits and lists that are no settings and have a name
// of their own. Some stand in packages that import nothing of the program, so
// one is declared by a comment line at the constant that holds it, with the
// constant's own comment as its meaning:
//
//	// stopGrace is how long a service has to end.
//	//
//	//nestbox:fixed stop_grace
//	const stopGrace = 30 * time.Second
//
// A list or a table has the line at its variable, and constants that make one
// value together have it at their block. A fixed value has one home; where it
// is needed elsewhere, that constant is used.

const fixedMark = "//nestbox:fixed"

// markLike finds the comments meant as a mark: a slip in its form, and no
// sentence that begins with the program's name.
var markLike = regexp.MustCompile(`^//\s*nestbox:fix|^//nestbox:`)

// twice is a fixed value that stands a second time, unmarked, in the package in
// (its folder under internal/), and why it does.
type twice struct {
	name, in, why string
}

const (
	twiceStart = "<!-- twice table -->"
	twiceEnd   = "<!-- end twice table -->"
)

const twoClients = "the client for Claude Code's releases, until there is one for both"

// defaultTwice is the table; the README of this tool holds the same one, and a
// test compares the two.
var defaultTwice = []twice{
	{"download_small_timeout", "download", twoClients},
	{"download_first_byte", "download", twoClients},
	{"download_stall", "download", twoClients},
	{"download_redirects_max", "download", twoClients},
}

// constantAt is a package-level constant, or a variable whose value can be read:
// where it stands and that value as text.
type constantAt struct {
	name, pkg, where, value string
}

// fixed records the marked values of a file, its package-level constants and
// variables, and which of the program's it uses.
func (s *defScan) fixed(e *env, tm *typedModule, p *typedPackage, f *ast.File) {
	taken := map[*ast.Comment]bool{}
	marks := func(doc *ast.CommentGroup) []*ast.Comment {
		var out []*ast.Comment
		if doc != nil {
			for _, c := range doc.List {
				if c.Text == fixedMark || strings.HasPrefix(c.Text, fixedMark+" ") {
					taken[c] = true
					out = append(out, c)
				}
			}
		}
		return out
	}
	// mark records what the marks of doc declare: the constants or the one
	// variable of names.
	mark := func(doc *ast.CommentGroup, names []*ast.Ident, block bool) {
		found := marks(doc)
		if len(found) == 0 {
			return
		}
		where := tm.where(e, names[0].Pos())
		if len(found) > 1 || len(names) > 1 && !block {
			s.bad("%s: %s stands for one name at one constant, variable or block of constants", where, fixedMark)
			return
		}
		d := &definition{registry: registryOf(kindFixed), where: where, pkg: p.path, hasDoc: strings.TrimSpace(doc.Text()) != "",
			name: strings.TrimSpace(strings.TrimPrefix(found[0].Text, fixedMark))}
		var values []string
		for _, id := range names {
			if id.Name == "_" {
				continue // a step of iota that is left out
			}
			obj := p.info.Defs[id]
			value, ok := s.valueText(p.info, obj)
			if !ok {
				s.bad("%s: %s %q: the value of %s is not one that can be read here", where, d.kind, d.name, id.Name)
			}
			if len(names) > 1 {
				value = id.Name + " " + value
			}
			d.holds = append(d.holds, varID(obj))
			values = append(values, value)
		}
		if len(values) == 0 {
			s.bad("%s: %s %q marks no value", where, d.kind, d.name)
		}
		d.value = strings.Join(values, ", ")
		s.add(d)
	}
	for _, decl := range f.Decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST && g.Tok != token.VAR {
			continue
		}
		var all []*ast.Ident
		for _, spec := range g.Specs {
			vs := spec.(*ast.ValueSpec)
			all = append(all, vs.Names...)
			if g.Lparen.IsValid() {
				mark(vs.Doc, vs.Names, false)
			} else {
				mark(g.Doc, vs.Names, false)
			}
		}
		if g.Lparen.IsValid() && g.Tok == token.CONST && len(all) > 0 {
			mark(g.Doc, all, true)
		}
		for _, id := range all {
			if obj := p.info.Defs[id]; id.Name != "_" && obj != nil {
				if value, ok := s.valueText(p.info, obj); ok {
					s.consts[varID(obj)] = constantAt{id.Name, p.path, tm.where(e, id.Pos()), value}
				}
			}
		}
	}
	for _, group := range f.Comments {
		for _, c := range group.List {
			if markLike.MatchString(c.Text) && !taken[c] {
				s.bad("%s: %q marks nothing; the line is %s and a name, in the comment of a package-level constant, variable or block of constants",
					tm.where(e, c.Pos()), c.Text, fixedMark)
			}
		}
	}
	if s.support(p.path) {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			if obj := p.info.Uses[id]; obj != nil && obj.Pkg() != nil && obj.Parent() == obj.Pkg().Scope() {
				s.uses[varID(obj)] = true
			}
		}
		return true
	})
}

// valueText is the value of a package-level constant or variable in words.
func (s *defScan) valueText(info *types.Info, obj types.Object) (string, bool) {
	if c, ok := obj.(*types.Const); ok {
		return constantText(c.Type(), c.Val()), true
	}
	v, ok := s.valueOf(obj)
	if !ok {
		return "", false
	}
	return s.exprText(v.info, v.x)
}

// exprText is the value of x: a constant, a list, map or struct of such values,
// or a package-level variable that holds one.
func (s *defScan) exprText(info *types.Info, x ast.Expr) (string, bool) {
	x = ast.Unparen(x)
	if tv := info.Types[x]; tv.Value != nil {
		return constantText(tv.Type, tv.Value), true
	}
	lit, ok := x.(*ast.CompositeLit)
	if !ok {
		v, ok := s.valueOf(usedObject(info, x))
		if !ok {
			return "", false
		}
		return s.exprText(v.info, v.x)
	}
	_, isStruct := info.TypeOf(lit).Underlying().(*types.Struct)
	var parts []string
	for _, el := range lit.Elts {
		before := ""
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			key, ok := "", true
			if id, field := kv.Key.(*ast.Ident); isStruct && field {
				key = id.Name
			} else if key, ok = s.exprText(info, kv.Key); !ok {
				return "", false
			}
			before, el = key+": ", kv.Value
		}
		value, ok := s.exprText(info, el)
		if !ok {
			return "", false
		}
		parts = append(parts, before+value)
	}
	return "[" + strings.Join(parts, ", ") + "]", true
}

// constantText writes a duration as the program does, 1m30s, a text in quotes
// and a number in full.
func constantText(t types.Type, v constant.Value) string {
	if n, ok := constant.Int64Val(constant.ToInt(v)); ok && namedPath(t) == "time.Duration" {
		return time.Duration(n).String()
	}
	switch v.Kind() {
	case constant.String:
		return strconv.Quote(constant.StringVal(v))
	case constant.Int:
		return v.ExactString()
	}
	return v.String()
}

// judgeFixed holds the marked values against the other constants and variables:
// each is used outside the tests, and none has the name (but for its first letter,
// which makes it exported) and the value of a marked one, but for those of the
// table of exceptions. In a whole tree a line of that table without its
// constant fails.
func (s *defScan) judgeFixed(table []twice, whole bool) {
	marked := map[string]bool{}
	for _, d := range s.defs {
		for _, h := range d.holds {
			marked[h] = true
		}
	}
	met := map[twice]bool{}
	for _, d := range s.defs {
		for _, h := range d.holds {
			if !s.uses[h] {
				s.bad("%s: %s %q: %s is used nowhere outside the tests", d.where, d.kind, d.name, h[strings.LastIndex(h, ".")+1:])
			}
			own, ok := s.consts[h]
			if !ok {
				continue
			}
		others:
			for id, c := range s.consts {
				if marked[id] || c.value != own.value || !strings.EqualFold(c.name, own.name) {
					continue
				}
				for _, t := range table {
					if t.name == d.name && s.module+"/internal/"+t.in == c.pkg {
						met[t] = true
						continue others
					}
				}
				s.bad("%s: %s has the name and the value of the %s %q (%s); use that one, or, where this is another matter, give it a name that says so or a mark of its own",
					c.where, c.name, d.kind, d.name, own.where)
			}
		}
	}
	for _, t := range table {
		if whole && !met[t] {
			s.bad("%s %q stands no second time in %s; take its line out of tools/gate/fixed.go and of the README", kindFixed, t.name, t.in)
		}
	}
}

// printFixed writes every fixed value, its value and its place, one a line with
// tabs between them, sorted by the name.
func printFixed(e *env, out io.Writer) error {
	tm, err := loadTyped(e)
	if err != nil {
		return err
	}
	var lines []string
	for _, d := range scanDefinitions(e, tm).defs {
		if d.kind == kindFixed {
			lines = append(lines, fmt.Sprintf("%s\t%s\t%s\n", d.name, d.value, d.where))
		}
	}
	sort.Strings(lines)
	_, err = io.WriteString(out, strings.Join(lines, ""))
	return err
}

// twiceRows renders the table as the README holds it.
func twiceRows(table []twice) [][]string {
	var out [][]string
	for _, t := range table {
		out = append(out, []string{"`" + t.name + "`", "`" + t.in + "`", t.why})
	}
	return out
}
