package coretest

import (
	"regexp"
	"strings"
	"testing"

	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
)

// CheckContentFields checks that the text of the proposing tool names every
// field a kind of change takes.
func CheckContentFields(t *testing.T, h *Harness, kind string) {
	t.Helper()
	r := h.Tool("entry", "c1", coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: []byte(`{"no_such_field":1}`)})
	if r.OK || !strings.Contains(r.Error.Message, `no field "no_such_field"; its fields are `) {
		t.Errorf("%s with an unknown field: %+v", kind, r.Error)
		return
	}
	var text string
	for _, tool := range decl.ToolsAt(h.W.Declarations(), decl.Place{Listed: true, Entry: true}) {
		if tool.Name == coredecl.ToolPropose {
			text = string(tool.InputSchema)
		}
	}
	_, text, _ = strings.Cut(text, " "+kind+": ")
	text, _, _ = strings.Cut(text, ". ")
	_, fields, _ := strings.Cut(r.Error.Message, "its fields are ")
	for _, f := range regexp.MustCompile(`[a-z_]+`).FindAllString(fields, -1) {
		if !regexp.MustCompile(`\b` + f + `\b`).MatchString(text) {
			t.Errorf("the tool's text does not name %s of %s: %q", f, kind, text)
		}
	}
}
