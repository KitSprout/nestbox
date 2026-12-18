package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Guards for the rule that every user-facing string is English and carries no
// internal reference. They read the string literals of every non-test Go file
// of this module and every line of the files users get as they are.

type guardLiteral struct {
	where string // file:line
	text  string
}

// allowCJK lists literals that may hold CJK runes. Each entry is a whole
// literal (exact) or a prefix, with the reason it is allowed.
var allowCJK = []struct {
	exact, prefix string
	reason        string
}{
	// Claude Code's own output and normalization tables go here when the
	// code needs them; nothing needs them at present.
}

// allowRefs lists literals that match the record-ID pattern without being an
// internal reference, each with the reason.
var allowRefs = map[string]string{
	"P50": "a percentile, the head of a column of diag perf",
	"P95": "a percentile, the head of a column of diag perf",
	"P99": "a percentile, the head of a column of diag perf",
}

// guardTextRoots are folders, relative to this module, whose files reach users
// as they are: none now, and any folder of files the program embeds once it
// has one. Each must hold files, so a moved folder fails instead of passing on
// nothing.
var guardTextRoots []string

var cjkRanges = &struct{ lo, hi []rune }{
	lo: []rune{0x3000, 0x3400, 0xAC00, 0xF900, 0xFF00},
	hi: []rune{0x30FF, 0x9FFF, 0xD7AF, 0xFAFF, 0xFFEF},
}

func isCJK(r rune) bool {
	for i := range cjkRanges.lo {
		if r >= cjkRanges.lo[i] && r <= cjkRanges.hi[i] {
			return true
		}
	}
	return false
}

// internalRef matches the forms of internal reference ids: decision numbers, ids of
// three capitals, a dash, a capital and two digits, and a bare capital with
// one or two digits (the letters the repository's public-text guard lists).
var internalRef = regexp.MustCompile(`\b(?:D|PL|RL|R|S|EA)\d{1,3}\b|\b[A-Z]{3}-[A-Z]\d{2}\b|\b[A-NP-SU-Z]\d{1,2}\b`)

// scanGuardLiterals returns the string literals of the non-test Go files under
// goRoot (testdata and hidden folders skipped) and the lines of every file
// under textRoots, with the number of Go files read.
func scanGuardLiterals(goRoot string, textRoots []string) ([]guardLiteral, int, error) {
	var out []guardLiteral
	goFiles := 0
	fset := token.NewFileSet()
	err := filepath.WalkDir(goRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != goRoot && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		goFiles++
		var bad error
		ast.Inspect(f, func(n ast.Node) bool {
			bl, ok := n.(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING || bad != nil {
				return bad == nil
			}
			s, err := strconv.Unquote(bl.Value)
			if err != nil {
				bad = fmt.Errorf("%s: cannot decode literal %s: %v", fset.Position(bl.Pos()), bl.Value, err)
				return false
			}
			out = append(out, guardLiteral{where: fset.Position(bl.Pos()).String(), text: s})
			return true
		})
		return bad
	})
	if err != nil {
		return nil, 0, err
	}
	for _, root := range textRoots {
		files := 0
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files++
			for i, line := range strings.Split(string(b), "\n") {
				out = append(out, guardLiteral{where: fmt.Sprintf("%s:%d", path, i+1), text: line})
			}
			return nil
		})
		if err != nil {
			return nil, 0, fmt.Errorf("scan %s: %w", root, err)
		}
		if files == 0 {
			return nil, 0, fmt.Errorf("scan %s: no files found", root)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].where < out[j].where })
	return out, goFiles, nil
}

func cjkAllowed(s string) bool {
	for _, a := range allowCJK {
		if (a.exact != "" && s == a.exact) || (a.prefix != "" && strings.HasPrefix(s, a.prefix)) {
			return true
		}
	}
	return false
}

// cjkProblems reports each literal holding a CJK rune that allowCJK does not
// list.
func cjkProblems(lits []guardLiteral) []string {
	var out []string
	for _, l := range lits {
		for _, r := range l.text {
			if !isCJK(r) {
				continue
			}
			if !cjkAllowed(l.text) {
				out = append(out, fmt.Sprintf("%s: non-English text %q (first rune %q U+%04X)", l.where, l.text, r, r))
			}
			break
		}
	}
	return out
}

// refProblems reports each literal matching the record-ID pattern that
// allowRefs does not list.
func refProblems(lits []guardLiteral) []string {
	var out []string
	for _, l := range lits {
		if !strings.ContainsAny(l.text, "0123456789") {
			continue // every reference has a digit; the pattern is slow to try
		}
		m := internalRef.FindString(l.text)
		if m == "" {
			continue
		}
		if _, ok := allowRefs[l.text]; ok {
			continue
		}
		out = append(out, fmt.Sprintf("%s: internal reference %q in %q", l.where, m, l.text))
	}
	return out
}

// moduleScan is the one scan of the module the guard tests share: reading
// and parsing every file is most of their time.
var moduleScan struct {
	once    sync.Once
	lits    []guardLiteral
	goFiles int
	err     error
}

func moduleLiterals(t *testing.T) []guardLiteral {
	t.Helper()
	moduleScan.once.Do(func() {
		moduleScan.lits, moduleScan.goFiles, moduleScan.err = scanGuardLiterals(".", guardTextRoots)
	})
	lits, goFiles, err := moduleScan.lits, moduleScan.goFiles, moduleScan.err
	if err != nil {
		t.Fatal(err)
	}
	if goFiles == 0 || len(lits) == 0 {
		t.Fatalf("read %d Go files and %d literals; the walk is broken", goFiles, len(lits))
	}
	return lits
}

func TestNoCJKInUserText(t *testing.T) {
	for _, p := range cjkProblems(moduleLiterals(t)) {
		t.Error(p)
	}
}

func TestNoInternalRefsInUserText(t *testing.T) {
	for _, p := range refProblems(moduleLiterals(t)) {
		t.Error(p)
	}
}

// The guard itself, on a planted tree: a CJK literal and a record ID in a
// non-test file and in a shipped text file are found; the same text in a test
// file or under testdata is not read.
func TestTextGuardFindsPlantedViolations(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cjk := "\u4e2d"
	ref := "D" + "12"
	src := fmt.Sprintf("package x\n\nvar a = %q\nvar b = %q\nvar c = \"plain\"\n", "text "+cjk, "see "+ref)
	write("go/x.go", src)
	write("go/x_test.go", src)
	write("go/testdata/y.go", src)
	write("shipped/notes.txt", "fine\nsee "+ref+" and "+cjk+"\n")

	lits, goFiles, err := scanGuardLiterals(filepath.Join(dir, "go"), []string{filepath.Join(dir, "shipped")})
	if err != nil {
		t.Fatal(err)
	}
	if goFiles != 1 {
		t.Errorf("read %d Go files, want 1 (test files and testdata are skipped)", goFiles)
	}
	if got := cjkProblems(lits); len(got) != 2 {
		t.Errorf("CJK problems = %q, want two (x.go and notes.txt)", got)
	}
	if got := refProblems(lits); len(got) != 2 {
		t.Errorf("reference problems = %q, want two (x.go and notes.txt)", got)
	}

	// Every form of id is found; the pieces are joined at run time so this
	// file holds none.
	for _, id := range []string{"D" + "12", "PL" + "3", "ARC-R" + "01", "TST-D" + "21", "TST-A" + "01", "SET-L" + "01",
		"FND-P" + "22", "SET-X" + "03", "the L" + "01 check", "S" + "39"} {
		if got := refProblems([]guardLiteral{{where: "x.go:1", text: "see " + id}}); len(got) != 1 {
			t.Errorf("%q: reference problems = %q, want one", id, got)
		}
	}
	for _, fine := range []string{"IPv4", "UTF-8", "Go 1.27.4", "linux/arm64", "SHA256", "x86", "HTTP/2", "T-shirt", "O2"} {
		if got := refProblems([]guardLiteral{{where: "x.go:1", text: fine}}); len(got) != 0 {
			t.Errorf("%q: reference problems = %q, want none", fine, got)
		}
	}

	if err := os.MkdirAll(filepath.Join(dir, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := scanGuardLiterals(filepath.Join(dir, "go"), []string{filepath.Join(dir, "empty")}); err == nil {
		t.Error("a text folder with no files passed; want an error")
	}
}
