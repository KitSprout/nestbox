package pattern

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestAPatternIsCompiledAtItsFirstUseAndOnce(t *testing.T) {
	bad := Late(`(`)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("one that is not valid is used")
			}
		}()
		bad()
	}()
	p := Late(`^a+$`)
	if !p().MatchString("aa") || p().MatchString("b") || p() != p() {
		t.Error("the pattern is not the one of its text, or is compiled each time")
	}
}

// What a file has at its top is run at the start of every process. There a pattern that takes
// long to compile is a late one, and each late one has to be valid, since nothing else says
// so before it is used.
func TestNoPatternThatTakesLongIsCompiledAtTheStart(t *testing.T) {
	long := regexp.MustCompile(`\\[pP][A-Z{]|\{\d*,?\d{2,}\}`)
	late, early := 0, 0
	err := filepath.WalkDir("..", func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, d := range f.Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.VAR {
				ast.Inspect(g, func(n ast.Node) bool {
					if _, is := n.(*ast.FuncLit); is {
						return false
					}
					call, is := n.(*ast.CallExpr)
					if !is || len(call.Args) != 1 {
						return true
					}
					sel, is := call.Fun.(*ast.SelectorExpr)
					lit, one := call.Args[0].(*ast.BasicLit)
					if !is || !one {
						return true
					}
					text, _ := strconv.Unquote(lit.Value)
					switch sel.Sel.Name {
					case "Late":
						late++
						if _, err := regexp.Compile(text); err != nil {
							t.Errorf("%s: %v", fset.Position(lit.Pos()), err)
						}
					case "MustCompile":
						early++
						if long.MatchString(text) {
							t.Errorf("%s: %s takes long to compile: use pattern.Late", fset.Position(lit.Pos()), text)
						}
					}
					return true
				})
			}
		}
		return nil
	})
	if err != nil || late < 30 || early < 10 {
		t.Fatalf("%d late and %d early patterns found, %v", late, early, err)
	}
}
