package main

import (
	"os"
	"strings"
	"testing"
)

func TestWhatGoesByClaudeCodeIsFound(t *testing.T) {
	for src, want := range map[string]string{
		"import \"nestbox/internal/claudetext\"":                     "imports claudetext",
		"import \"nestbox/internal/claudeway\"":                      "",
		"import \"example.com/internal/claudetext\"":                 "",
		"var a = \"the mode dontAsk denies it\"":                     "has the word dontAsk in line 2",
		"var a = `{\"PreToolUse\": []}`":                             "has the word PreToolUse in line 2",
		"// dontAsk is a mode.\nvar a = \"dontAskMe\"":               "",
		"var a = \"Stop\"":                                           "",
		"import \"nestbox/internal/decl\"\nvar a = decl.HookStop":    "uses decl.HookStop in line 3",
		"import \"nestbox/internal/decl\"\nvar a = decl.HookRequest": "",
		"import d \"nestbox/internal/decl\"\nvar a = d.HookStop":     "uses decl.HookStop in line 3",
		"import \"nestbox/internal/decl\"\nvar a decl.HookEvent":     "",
		"import \"nestbox/internal/decl\"\nvar a = decl.Hook":        "",
	} {
		if got, err := namesClaude("nestbox")("x.go", []byte("package x\n"+src)); got != want || err != nil {
			t.Errorf("%s: %q, %v", src, got, err)
		}
	}
	if _, err := namesClaude("nestbox")("x.go", []byte("package")); err == nil {
		t.Error("a file that does not parse passes")
	}
}

func TestAPackageThatIsNotListedAndOneThatIsForNothingFail(t *testing.T) {
	found := map[string]string{"internal/launch/env.go": "imports claudecli", "internal/inbox/plan/plan.go": "imports claudetext", "internal/inbox/plan/rows.go": "imports claudetext"}
	got := claudeProblems([]string{"launch", "usage"}, found, true)
	if len(got) != 2 || !strings.HasPrefix(got[0], "go/internal/inbox/plan/plan.go imports claudetext, and inbox/plan is not on the list") || !strings.HasPrefix(got[1], "usage goes by Claude Code no more") {
		t.Errorf("%q", got)
	}
	if got := claudeProblems([]string{"launch", "inbox/plan", "usage"}, found, false); len(got) != 0 {
		t.Errorf("of a part of the tree: %q", got)
	}
}

// The list in the code and the one in the README are the same list.
func TestTheREADMEHoldsTheListOfWhatGoesByClaudeCode(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(b), claudeStart)
	in, _, is := strings.Cut(rest, claudeEnd)
	if got := strings.Join(strings.Fields(in), " "); !is || got != claudeRows(claudePackages) {
		t.Errorf("the README has\n%s\nthe code\n%s", got, claudeRows(claudePackages))
	}
}
