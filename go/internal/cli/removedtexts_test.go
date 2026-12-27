package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// literalText joins the string literals of a concatenation; a part that is
// not a literal becomes a mark, so "nestbox logs " + folder reads as
// "nestbox logs \x00".
func literalText(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		l, lok := literalText(x.X)
		r, rok := literalText(x.Y)
		if !lok && !rok {
			return "", false
		}
		if !lok {
			l = "\x00"
		}
		if !rok {
			r = "\x00"
		}
		return l + r, true
	case *ast.ParenExpr:
		return literalText(x.X)
	}
	return "", false
}

// removedPattern finds a text that tells the user to run a removed form.
func removedPattern(f Removed) *regexp.Regexp {
	words := regexp.QuoteMeta("nestbox " + strings.Join(f.Words, " "))
	switch {
	case f.Flag != "":
		return regexp.MustCompile(words + `(?: --[a-z-]+)* --` + f.Flag + `\b`)
	case f.Arg:
		return regexp.MustCompile(words + ` (?:\x00|<|%)`)
	}
	return regexp.MustCompile(words + `(?: |$|[.,;:)"'])`)
}

func TestNoTextTheProgramPrintsNamesARemovedForm(t *testing.T) {
	t.Parallel()
	var patterns []*regexp.Regexp
	for _, f := range RemovedForms() {
		patterns = append(patterns, removedPattern(f))
	}
	fset := token.NewFileSet()
	files := 0
	err := filepath.WalkDir("..", func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			strings.Contains(path, "testdata") || filepath.Base(path) == "removed.go" {
			return err
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		files++
		ast.Inspect(file, func(n ast.Node) bool {
			e, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			text, ok := literalText(e)
			if !ok {
				return true
			}
			for _, p := range patterns {
				if p.MatchString(text) {
					t.Errorf("%s: %q names a removed form", fset.Position(e.Pos()), text)
				}
			}
			return false
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 50 {
		t.Fatalf("only %d program files were read", files)
	}
}
