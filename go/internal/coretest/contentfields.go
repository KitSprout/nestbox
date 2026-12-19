package coretest

import (
	"regexp"
	"strings"
	"testing"

	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
)

// CheckContentFields holds the text of the tool that proposes to the fields a
// kind of change takes: each must be named there, but for those in but.
func CheckContentFields(t *testing.T, h *Harness, kind string, but ...string) {
	t.Helper()
	r := h.Tool("entry", "c1", coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: []byte(`{"no_such_field":1}`)})
	if r.OK || !strings.Contains(r.Error.Message, `no field "no_such_field"; its fields are `) {
		t.Errorf("%s with an unknown field: %+v", kind, r.Error)
		return
	}
	d := decl.New("core")
	coredecl.Declare(d)
	var text string
	for _, tool := range d.Tools() {
		if tool.Name == coredecl.ToolPropose {
			text = string(tool.Schema)
		}
	}
	_, text, _ = strings.Cut(text, " "+kind+": ")
	text, _, _ = strings.Cut(text, ". ")
	_, fields, _ := strings.Cut(r.Error.Message, "its fields are ")
	for _, f := range regexp.MustCompile(`[a-z_]+`).FindAllString(fields, -1) {
		skip := false
		for _, b := range but {
			skip = skip || f == b
		}
		if !skip && !regexp.MustCompile(`\b`+f+`\b`).MatchString(text) {
			t.Errorf("the tool's text does not name %s of %s: %q", f, kind, text)
		}
	}
}
