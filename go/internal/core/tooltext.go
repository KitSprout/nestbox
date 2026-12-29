package core

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// A tool with a command answers in the text of its command: all that the command
// prints, as one plain text. The operation's handler gives one reply whoever
// asks; the text is laid out from it here, by the declaration of the command, as
// the command line does.

// toolText is how a call of a tool with a command is answered.
type toolText struct {
	w        *Warden
	command  decl.Command
	verbose  bool
	filtered bool   // an argument narrows the list
	limit    int    // the most rows shown; 0 for all
	before   string // a line in front of the text
}

// notFilters are the arguments of a list's tool that narrow nothing.
var notFilters = []string{"all", "limit", "verbose"}

// asCommand reads the arguments of a tool's call as its command's options: the
// rows of a list are cut as the command cuts them, and an operation that cuts
// its own is given the number. The error is for the caller.
func (w *Warden) asCommand(c decl.Command, raw json.RawMessage) (*toolText, json.RawMessage, error) {
	t := &toolText{w: w, command: c}
	args := map[string]json.RawMessage{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, nil, fmt.Errorf("the arguments are not an object: %w", err)
		}
	}
	given := func(name string) bool {
		v := strings.TrimSpace(string(args[name]))
		return v != "" && !slices.Contains([]string{"null", "false", `""`, "[]"}, v)
	}
	t.verbose = given("verbose")
	for name := range args {
		t.filtered = t.filtered || given(name) && !slices.Contains(notFilters, name)
	}
	l := c.List
	if l == nil || l.Limit == 0 {
		return t, raw, nil
	}
	switch {
	case given("limit"):
		if json.Unmarshal(args["limit"], &t.limit) != nil || t.limit < 1 || t.limit > coredecl.ListMaxRows {
			return nil, nil, fmt.Errorf("limit: must be from 1 to %d", coredecl.ListMaxRows)
		}
	case len(l.CutWith) == 0 || slices.ContainsFunc(l.CutWith, given):
		t.limit = l.Limit
	}
	delete(args, "limit")
	if l.LimitArg && t.limit > 0 {
		args["limit"], _ = json.Marshal(t.limit)
	}
	raw, err := json.Marshal(args)
	return t, raw, err
}

// of is the text of a reply.
func (t *toolText) of(data any) (string, error) {
	reply, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	c := t.command
	answered := c.JSON != nil && c.Shaped() && !c.TextOfReply
	if answered {
		if reply, err = c.Public(reply, t.w.host, decl.Pick{Verbose: true}, t.limit); err != nil {
			return "", err
		}
	}
	var b strings.Builder
	out := t.w.sessionOut(&b)
	if t.before != "" {
		out.Line(0, 0, t.before)
		out.Blank()
	}
	if c.List == nil {
		err = c.Render(reply, out)
		return b.String(), err
	}
	member := c.List.Rows
	if answered {
		member = decl.Rows
	}
	var obj map[string]json.RawMessage
	var rows []map[string]json.RawMessage
	if err = json.Unmarshal(reply, &obj); err == nil && len(obj[member]) > 0 {
		err = json.Unmarshal(obj[member], &rows)
	}
	if err != nil {
		return "", err
	}
	total, _ := c.List.Count(obj, len(rows))
	if answered {
		_ = json.Unmarshal(obj["total"], &total)
		total = max(total, len(rows))
	}
	if t.limit > 0 && len(rows) > t.limit {
		rows = rows[:t.limit]
	}
	textfmt.ListText{Out: out, Zone: time.Local, Now: t.w.clk.Now(), Home: t.w.o.Layout.Home, Full: t.verbose}.Show(c.List, obj, rows, t.filtered)
	if more := total - len(rows); more > 0 {
		out.Line(0, 0, fmt.Sprintf("... %d more (limit takes up to %d)", more, coredecl.ListMaxRows))
	}
	return b.String(), nil
}

// sessionOut writes plain text for a session, whose hints name tools.
func (w *Warden) sessionOut(b *strings.Builder) *textfmt.Out {
	out := textfmt.New(b, textfmt.Plain, 0)
	out.ForSession(w.toolOf)
	return out
}

// toolOf is the tool that does what the command does; "" for none.
func (w *Warden) toolOf(command string) string {
	for _, d := range w.decls {
		for _, t := range d.Tools() {
			if t.Command == command {
				return t.Name
			}
		}
	}
	return ""
}
