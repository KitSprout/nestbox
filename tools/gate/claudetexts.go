package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// What nestbox goes by of Claude Code's own texts stands in one package,
// claudetext, and is registered there (decl.Pattern). A pattern names the texts
// that tell it, so the definitions step knows them by what they are: no other
// package holds one, however it came there. The places are not listed anywhere
// but at a pattern that says it stands in another package (In).
//
//   - A text (Texts) is found in a longer one, and the greater part of it is
//     found by itself (fragmentMin). The case of the letters counts: nestbox says some
//     of the same things in words of its own.
//   - A word (Words) is found as a whole text, in quotes in a longer one, or as
//     the name of a JSON field, whose letters may be of either case.
//   - Both are found in a regular expression too, whatever stands behind a
//     backslash there.
//   - The message of a debug log's line is not read outside claudetext, so that
//     a line that is registered nowhere is not matched elsewhere either.
//
// A constant of claudetext used by its name is not a text held elsewhere. The
// test support, which writes such lines for the tests, is free.

// fragmentMin is the length from which a part of a registered text counts as
// held, when it has more than one word and is at least half of the text: less can
// be a name that nestbox uses as well.
const fragmentMin = 12

// claudePattern is what a pattern of the registry says tells it.
type claudePattern struct {
	name, in     string
	texts, words []string
}

// writtenText is a text that a production file holds, or the name of a JSON field.
type writtenText struct {
	pkg, where, text string
	field            bool
}

func (s *defScan) claudetext() string { return s.module + "/internal/claudetext" }

// readPattern reads the texts of a pattern, which must be constants.
func readPattern(s *defScan, v written) {
	p := claudePattern{name: v.of.name}
	list := func(field string) []string {
		x := v.fields[field]
		if x == nil {
			return nil
		}
		lit, ok := ast.Unparen(x).(*ast.CompositeLit)
		if !ok {
			s.bad("%s: pattern %q: its %s are not written there as a list", v.of.where, v.of.name, field)
			return nil
		}
		var out []string
		for _, el := range lit.Elts {
			text, ok := constString(v.in.info, el)
			if !ok || strings.TrimSpace(text) == "" {
				s.bad("%s: pattern %q: one of its %s is not a constant, or is empty", v.of.where, v.of.name, field)
				continue
			}
			out = append(out, text)
		}
		return out
	}
	p.texts, p.words = list("Texts"), list("Words")
	p.in, _ = constString(v.in.info, v.fields["In"])
	s.patterns = append(s.patterns, p)
}

// texts notes the texts a production file holds: each literal, a sum of
// literals as one, and the names of JSON fields; and it refuses a reading of a
// debug line's message.
func (s *defScan) texts(e *env, tm *typedModule, p *typedPackage, f *ast.File) {
	if p.path == s.claudetext() || s.support(p.path) {
		return
	}
	note := func(at token.Pos, text string, field bool) {
		s.written = append(s.written, writtenText{p.path, tm.where(e, at), text, field})
	}
	tags := map[*ast.BasicLit]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ImportSpec:
			return false
		case *ast.Field:
			if x.Tag != nil {
				tags[x.Tag] = true
				raw, _ := strconv.Unquote(x.Tag.Value)
				if name, _, _ := strings.Cut(reflect.StructTag(raw).Get("json"), ","); name != "" {
					note(x.Tag.Pos(), name, true)
				}
			}
		case *ast.BinaryExpr:
			if text, ok := sumOfLiterals(x); ok {
				note(x.Pos(), text, false)
				return false
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING && !tags[x] {
				text, _ := strconv.Unquote(x.Value)
				note(x.Pos(), text, false)
			}
		case *ast.SelectorExpr:
			if v, ok := p.info.Uses[x.Sel].(*types.Var); ok && v.IsField() && v.Name() == "Msg" &&
				v.Pkg() != nil && v.Pkg().Path() == s.claudetext() {
				s.bad("%s: the message of a debug log's line is read here; what a line says is a value of claudetext", tm.where(e, x.Pos()))
			}
		}
		return true
	})
}

// sumOfLiterals is the text of literals added to one another.
func sumOfLiterals(x ast.Expr) (string, bool) {
	switch x := ast.Unparen(x).(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			text, err := strconv.Unquote(x.Value)
			return text, err == nil
		}
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			a, ok := sumOfLiterals(x.X)
			b, too := sumOfLiterals(x.Y)
			return a + b, ok && too
		}
	}
	return "", false
}

// judgePatterns refuses the texts of a pattern outside its package.
func (s *defScan) judgePatterns() {
	sort.Slice(s.patterns, func(i, j int) bool { return s.patterns[i].name < s.patterns[j].name })
	for _, w := range s.written {
		for _, p := range s.patterns {
			if p.in != "" && w.pkg == s.module+"/internal/"+p.in {
				continue
			}
			if text, held := p.holds(w); held {
				s.bad("%s: %q holds a text of Claude Code (%q of the pattern %s); it stands in claudetext alone, which gives what it says as a value",
					w.where, shortened(w.text), text, p.name)
				break
			}
		}
	}
}

// holds tells whether a written text is one of the pattern's, and which.
func (p claudePattern) holds(w writtenText) (string, bool) {
	text := strings.ReplaceAll(w.text, `\`, "")
	for _, word := range p.words {
		if w.text == word || w.field && strings.EqualFold(w.text, word) || strings.Contains(text, `"`+word+`"`) {
			return word, true
		}
	}
	if w.field {
		return "", false
	}
	part := strings.TrimSpace(text)
	for _, t := range p.texts {
		if strings.Contains(text, strings.TrimSpace(t)) ||
			len(part) >= fragmentMin && 2*len(part) >= len(t) && strings.Contains(part, " ") && strings.Contains(t, part) {
			return t, true
		}
	}
	return "", false
}

func shortened(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "..."
	}
	return s
}
