package view

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"nestbox/internal/changes/values"
	"nestbox/internal/core"
	"nestbox/internal/decl"
)

// isOwnAllow reports an allow rule nestbox wrote for its own tools.
func isOwnAllow(x ShownSetting) bool {
	var text string
	if json.Unmarshal(x.Value, &text) != nil {
		return false
	}
	return strings.HasPrefix(text, toolPrefix)
}

// renderOverview prints the settings with no folder named: the host's
// keys (the fixed ones, then any other not at its default), then a row of
// values in effect per folder, then where to look further.
func renderOverview(s *Shown, out decl.Out) {
	for _, w := range s.Warnings {
		out.Notice("warning: " + w)
	}
	var rows [][2]string
	byKey := map[string]NestboxValue{}
	for _, v := range s.Nestbox {
		byKey[v.Key] = v
	}
	for _, k := range hostKeys {
		if v, ok := byKey[k]; ok {
			rows = append(rows, [2]string{k, "= " + noted(v)})
		}
	}
	for _, v := range s.Nestbox {
		if v.Set && !slices.Contains(hostKeys, v.Key) {
			rows = append(rows, [2]string{v.Key, "= " + noted(v)})
		}
	}
	out.Entries(0, rows)
	out.Blank()
	cells := make([][]string, 0, len(s.Folders))
	for _, f := range s.Folders {
		cells = append(cells, []string{f.Folder, f.PermissionMode, f.Sandbox, f.Model, subscribeWords(f.Subscribe),
			f.Messaging, f.Inbound})
	}
	// The folder, its permission mode and its model are typed back whole;
	// the subscription gives way first in a narrow window.
	out.GridText([]string{"FOLDER", "PERMISSION MODE", "SANDBOX", "MODEL", "SUBSCRIBE", "MESSAGING", "INBOUND"},
		cells, []int{0, 1, 3}, []int{4})
	out.Do(decl.Hint{Text: "Run {do} for one folder, 'nestbox settings keys' for every key.", Command: "settings",
		Args: []decl.HintArg{{Name: "folder", Value: "<name>", Flag: true}}})
}

// noted is a value as the overview lists it, with the note of a value that
// does not take effect.
func noted(v NestboxValue) string {
	if v.Note != "" {
		return values.Listed(v.Value) + " (" + v.Note + ")"
	}
	return values.Listed(v.Value)
}

// renderFolder prints one folder's screen: the conditions first, its line
// (name, path, Claude Code version), a row per key with its value in effect
// and level, the lines that apply only now, and where to look further.
func renderFolder(s *Shown, out decl.Out) {
	for _, w := range s.Warnings {
		out.Notice("warning: " + w)
	}
	head := []string{s.Folder}
	if s.Path != "" {
		head = append(head, values.Home(s.Path))
	}
	if s.ClaudeVersion != "" {
		head = append(head, "Claude Code "+s.ClaudeVersion)
	}
	out.Heading(strings.Join(head, "  "))
	out.Blank()
	cells := make([][]string, 0, len(s.Rows))
	mode := ""
	for _, r := range s.Rows {
		cells = append(cells, []string{r.Key, r.Value, strings.Join(r.Levels, ", ")})
		if r.Key == ccDefaultMode || strings.HasSuffix(r.Key, ".permission_mode") {
			mode = r.Value
		}
	}
	// The key is typed back whole; a long value gives way first.
	out.GridText([]string{"KEY", "VALUE", "LEVEL"}, cells, []int{0}, []int{1})
	var lines []string
	if r := s.Running; r != nil && r.UntilRestart != nil {
		now := "none"
		if len(*r.UntilRestart) > 0 {
			now = strings.Join(*r.UntilRestart, " ")
		}
		lines = append(lines, "Start options until the restart: "+now)
	}
	switch {
	case len(s.DeniedTools) == 1 && s.DeniedTools[0] == "every nestbox tool":
		lines = append(lines, "A deny rule turns off every nestbox tool.")
	case len(s.DeniedTools) > 0:
		lines = append(lines, "A deny rule turns off these nestbox tools: "+strings.Join(s.DeniedTools, ", ")+".")
	}
	if s.Folder == core.EntryFolder && mode == "dontAsk" {
		lines = append(lines, "The entry's dontAsk mode denies changes_confirm; run 'nestbox changes confirm <id>' "+
			"at a terminal to confirm a change.")
	}
	if len(lines) > 0 {
		out.Blank()
		for _, l := range lines {
			out.Line(0, 2, l)
		}
	}
	more := decl.Hint{Text: "Run {do} to list every key and rule with its file.", Command: "settings",
		Args: []decl.HintArg{{Name: "folder", Value: s.Folder, Flag: true}, {Name: "effective", Flag: true}}}
	if s.OtherKeys > 0 {
		more.Text = strconv.Itoa(s.OtherKeys) + " " + values.Plural(s.OtherKeys, "other key", "other keys") + "; r" + more.Text[1:]
	}
	out.Do(more)
}
