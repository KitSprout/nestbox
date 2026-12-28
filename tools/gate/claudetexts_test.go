package main

import (
	"slices"
	"strings"
	"testing"
)

// textFiles are a claudetext with its registry, a module that declares it, and
// a layout with a file's name of its own.
func textFiles(more map[string]string) map[string]string {
	files := map[string]string{
		"go/internal/claudetext/claudetext.go": `package claudetext

import "nestbox/internal/decl"

const (
	patUp   = "[bridge:init] Registered, server environmentId="
	patDown = "Error: Server unreachable for"
	Consent = "remoteDialogSeen"
)

type DebugLine struct{ Level, Msg string }

func (l DebugLine) Up() bool { return l.Msg == patUp }

var Patterns = []decl.Pattern{
	{Name: "bridge_up", Doc: "It is there.", Texts: []string{patUp, "[bridge:"}},
	{Name: "gave_up", Doc: "It gave up.", Texts: []string{patDown}},
	{Name: "consent", Doc: "The key.", Words: []string{Consent, "orgId"}},
	{Name: "pointer", Doc: "A file.", Words: []string{"pointer.json"}, In: "layout"},
}
`,
		"go/internal/capabilities/capabilities.go": `package capabilities

import (
	"nestbox/internal/claudetext"
	"nestbox/internal/decl"
)

var able = []decl.Capability{{Name: "login", Doc: "The login."}}

func Declare(d *decl.Decl) {
	d.Pattern(claudetext.Patterns...)
	d.Capability(able...)
}
`,
		"go/internal/layout/layout.go": `package layout

const Pointer = "pointer.json"
`,
	}
	for name, text := range more {
		files[name] = text
	}
	return files
}

// textProblems are the problems but for those of the stubs, which use nothing of
// what they declare.
func textProblems(t *testing.T, files map[string]string) []string {
	t.Helper()
	return slices.DeleteFunc(definitionProblems(t, textFiles(files)), func(p string) bool {
		return strings.HasPrefix(p, "go/internal/events/") || strings.HasPrefix(p, "go/internal/plugin/")
	})
}

func TestWhatAReaderDoesWithClaudetextIsNoTextHeldElsewhere(t *testing.T) {
	if p := textProblems(t, map[string]string{
		"go/internal/online/online.go": `package online

import "nestbox/internal/claudetext"

const key = claudetext.Consent

type answer struct {
	Org string ` + "`json:\"org_id\"`" + `
}

func read(l claudetext.DebugLine) (string, bool) {
	return "the key " + claudetext.Consent + " is missing; server unreachable for now, " + key + l.Level, l.Up()
}

// A word of its own and a part too small to be the text's.
const said = "Registered, " + "server"
`,
		"go/internal/fakeclaude/fakeclaude.go": `package fakeclaude

const line = "[bridge:init] Registered, server environmentId=env_1"
`,
	}); len(p) != 0 {
		t.Errorf("problems:\n  %s", strings.Join(p, "\n  "))
	}
}

func TestATextOfClaudeCodeHeldElsewhereIsRefused(t *testing.T) {
	// The place is one that no table names.
	problems := textProblems(t, map[string]string{
		"go/internal/reports/later/later.go": `package later

import (
	"strings"

	"nestbox/internal/claudetext"
)

const whole = "[bridge:init] Registered, server environmentId="

type answer struct {
	Org string ` + "`json:\"orgid,omitempty\"`" + `
}

func read(l string, d claudetext.DebugLine) bool {
	return strings.Contains(l, "Registered, server environment") ||
		strings.Contains(l, "Error: Server " +
			"unreachable for 5 minutes") ||
		strings.HasPrefix(l, "[bridge:other] A line that is registered nowhere") ||
		l == "remoteDialogSeen" || l == "pointer.json" ||
		strings.HasPrefix(d.Msg, "Whatever it says")
}

type wrap struct{ claudetext.DebugLine }

func more(l string, w wrap) bool {
	return strings.Contains(l, "\"orgId\":") || l == "^\\[bridge:init\\] Registered" || w.Msg == ""
}
`,
	})
	for _, want := range [][]string{
		{"later.go:9:", "bridge_up"},
		{"later.go:12:", `"orgid"`, "consent"},
		{"later.go:16:", `"Registered, server environment"`, "bridge_up"},
		{"later.go:17:", "gave_up"},
		{"later.go:19:", "bridge_up"},
		{"later.go:20:", `"remoteDialogSeen"`, "consent"},
		{"later.go:20:", `"pointer.json"`, "pointer"},
		{"later.go:21:", "the message of a debug log's line is read here"},
		{"later.go:27:", "orgId", "consent"},
		{"later.go:27:", "Registered", "bridge_up"},
		{"later.go:27:", "the message of a debug log's line is read here"},
	} {
		wantProblem(t, problems, want...)
	}
	if len(problems) != 11 {
		t.Errorf("%d problems:\n  %s", len(problems), strings.Join(problems, "\n  "))
	}
}

func TestAPatternAndACapabilityFollowTheRulesOfARegistry(t *testing.T) {
	problems := textProblems(t, map[string]string{
		"go/internal/later/later.go": `package later

import "nestbox/internal/decl"

var text = "made at run time"

var lost = []decl.Pattern{{Name: "gave_up", Doc: "Again."}, {Name: "Bad-Name"}, {Name: "moving", Doc: "It moves.", Texts: []string{text, " "}}}

var never = decl.Capability{Name: "login", Doc: "Again."}
`,
	})
	for _, want := range []string{
		`pattern "gave_up" is declared again`, `pattern "gave_up" is never given to its declaration with Decl.Pattern`,
		`pattern "Bad-Name" is not a lowercase name`, `pattern "Bad-Name" has no Doc`,
		`pattern "moving": one of its Texts is not a constant, or is empty`,
		`capability "login" is declared again`, `capability "login" is never given to its declaration with Decl.Capability`,
	} {
		wantProblem(t, problems, "later.go", want)
	}
}
