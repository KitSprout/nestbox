package fakeclaude

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/claudetext"
)

func TestAMalformedBlockOfSamplesIsRefused(t *testing.T) {
	t.Parallel()
	good := "# what the file is\n\n== a_line 2.1.358 2026-12-28 run\n[DEBUG] one {{env}}\n\n== a_line/two 2.1.358 2026-12-28 page\n{}\n"
	got, err := parseSamples(good)
	want := []Sample{{Name: "a_line", Version: "2.1.358", Date: "2026-12-28", From: "run", Text: "[DEBUG] one {{env}}"},
		{Name: "a_line", Variant: "two", Version: "2.1.358", Date: "2026-12-28", From: "page", Text: "{}"}}
	if err != nil || len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("%+v %v, want %+v", got, err, want)
	}
	head := "== a_line 2.1.358 2026-12-28 run\n"
	for what, text := range map[string]string{
		"text before the first block": "one\n" + head + "x\n",
		"a field too few":             "== a_line 2.1.358 2026-12-28\nx\n",
		"a field too many":            "== a_line 2.1.358 2026-12-28 run now\nx\n",
		"no version":                  "== a_line 2.1 2026-12-28 run\nx\n",
		"no date":                     "== a_line 2.1.358 2026-13-40 run\nx\n",
		"another source":              "== a_line 2.1.358 2026-12-28 guess\nx\n",
		"a name in capitals":          "== A_line 2.1.358 2026-12-28 run\nx\n",
		"an empty variant":            "== a_line/ 2.1.358 2026-12-28 run\nx\n",
		"no text":                     head + "\n",
		"a name twice":                head + "x\n" + head + "y\n",
		"a placeholder not closed":    head + "a {{env\n",
		"a placeholder with a blank":  head + "a {{ env }}\n",
	} {
		if got, err := parseSamples(text); err == nil {
			t.Errorf("%s: read as %+v", what, got)
		}
	}
}

func TestASampleIsFilledWithItsValuesAndNoOthers(t *testing.T) {
	t.Parallel()
	if got := fill("bridge_registered", "env", "env_1"); got != "[DEBUG] [bridge:init] Registered, server environmentId=env_1" {
		t.Errorf("filled: %q", got)
	}
	for what, f := range map[string]func(){
		"an unknown name":        func() { fill("no_such_line") },
		"a value missing":        func() { fill("bridge_registered") },
		"an unknown placeholder": func() { fill("bridge_registered", "env", "e", "more", "m") },
		"a value without a name": func() { fill("bridge_registered", "env") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", what)
				}
			}()
			f()
		}()
	}
}

// What the stand-in writes of Claude Code stands in samples.txt: none of its
// code holds a line of a log, a text or word of a pattern, or a part of a sample
// that has more than one word and is long enough to be no accident.
func TestNoCodeOfTheStandInHoldsATextOfClaudeCode(t *testing.T) {
	t.Parallel()
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range files {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			if of := ofClaudeCode(s); of != "" && !reads[s] {
				t.Errorf("%s: %q holds %s", fset.Position(lit.Pos()), s, of)
			}
			return true
		})
	}
	for _, s := range []string{"[DEBUG] anything", "Opening browser to sign in…", "x: requires one of: y", "loginExpiresAt", "Paste code here if"} {
		if ofClaudeCode(s) == "" {
			t.Errorf("%q passes", s)
		}
	}
}

// reads are the words that the stand-in is given or finds, as Claude Code does,
// and does not write of itself: an option, two requests, a key and a file.
var reads = map[string]bool{claudetext.KeepEnvironment: true, "get_usage": true, "get_binary_version": true,
	claudetext.TrustField: true, "bridge-pointer.json": true}

// ofClaudeCode says what of Claude Code a text holds, "" for nothing.
func ofClaudeCode(s string) string {
	const least = 12
	for _, level := range []string{"[DEBUG]", "[ERROR]", "[WARN]"} {
		if strings.HasPrefix(s, level) {
			return "a line of a log"
		}
	}
	for _, p := range claudetext.Patterns {
		if slices.Contains(p.Words, s) || slices.ContainsFunc(p.Texts, func(text string) bool { return strings.Contains(s, text) }) {
			return "a text of the pattern " + p.Name
		}
	}
	long := func(s string) bool { return len(s) >= least && strings.Contains(s, " ") }
	for _, sample := range Samples() {
		for _, piece := range placeholder.Split(sample.Text, -1) {
			piece = strings.TrimSpace(piece)
			if long(piece) && strings.Contains(s, piece) || long(strings.TrimSpace(s)) && strings.Contains(piece, strings.TrimSpace(s)) {
				return "a part of the sample " + sample.key()
			}
		}
	}
	return ""
}
