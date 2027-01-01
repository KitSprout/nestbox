// Package wording has the words of a change of a Claude Code setting: the summary, in
// words of its own for the settings that people meet daily, the rows below it, and
// what is true once the change is applied.
package wording

import (
	"encoding/json"
	"fmt"
	"maps"
	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/values"
	"nestbox/internal/changes/view"
	"nestbox/internal/core"
	"nestbox/internal/core/confirm"
	"slices"
	"strings"
	"unicode/utf8"
)

// In says where a setting that is written as cc counts, for a sentence; others are
// the folders that read the same file.
func In(cc stored.Claude, others []string) string {
	switch {
	case cc.Target == "user":
		return "in every folder"
	case cc.Of() == core.EntryFolder && len(others) == 0:
		return "in the entry"
	case len(others) == 0:
		return "in the folder " + cc.Of()
	}
	all := append([]string{cc.Of()}, others...)
	return "in the folders " + strings.Join(all[:len(all)-1], ", ") + " and " + all[len(all)-1]
}

// hasParts says whether a value is a list or a group.
func hasParts(v ccsettings.Value) bool {
	_, list := itemsIn(v)
	_, group := membersOf(v)
	return list || group
}

// What says a Claude Code setting write in words: "set model to
// \"opus\"", "remove model", "add \"Bash(ls)\" to permissions.allow".
func What(w ccsettings.Write) string {
	path := w.Path.String()
	switch w.Op {
	case ccsettings.OpRemove:
		return "remove " + path
	case ccsettings.OpAddItem:
		return fmt.Sprintf("add %s to %s", asWritten(w.Items), path)
	case ccsettings.OpRemoveItem:
		return fmt.Sprintf("drop %s from %s", asWritten(w.Items), path)
	}
	return fmt.Sprintf("set %s to %s", path, w.Value)
}

// asWritten are items as JSON writes them.
func asWritten(items []json.RawMessage) string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = string(it)
	}
	return strings.Join(out, ", ")
}

// NoItem says that a list has every item to add already, or none to drop; "" for
// any other change.
func NoItem(cc stored.Claude) string {
	switch {
	case len(cc.Add) > 0:
		return cc.Path + " has " + ItemsText(cc.Add) + " already"
	case len(cc.Drop) > 0:
		return cc.Path + " does not have " + ItemsText(cc.Drop)
	}
	return ""
}

// RevertSummary says that the value before a write is put back; changed, that
// somebody has written another one since. Of a list or a group it does not name what
// is in it: the rows say what changes, and the rest may be a secret.
func RevertSummary(key, in string, before ccsettings.Value, changed bool) string {
	text := "Put " + key + " back as it was before " + in
	if !before.Present {
		text = "Remove " + key + " again " + in
	} else if v, short := values.Short(values.Shown(before.Raw)); short && !hasParts(before) {
		text = "Put " + key + " back to " + v + " " + in
	}
	if changed {
		text += ", though it was changed since"
	}
	return text + "."
}

// Timing says when a Claude Code setting takes effect, as the words
// after "applies"; for a key nestbox does not know, Claude Code decides, in
// new sessions at the latest.
func Timing(p ccsettings.Path, op ccsettings.Op) string {
	s := p.String()
	switch {
	case s == "model" || s == "effortLevel" || s == "modelSettings" || s == "permissions.defaultMode" ||
		strings.HasPrefix(s, "modelSettings."):
		return "to new sessions"
	case strings.HasPrefix(s, "permissions.additionalDirectories") && (op == ccsettings.OpRemove || op == ccsettings.OpRemoveItem):
		return "at once to additions; a removed working folder needs its session restarted"
	case view.HeadingOf(s) == view.HeadingOther:
		return "to new sessions, maybe sooner"
	}
	return "at once, also in running sessions"
}

// Outcome is what is true of a Claude Code setting once its change is
// applied: "cleanupPeriodDays is 30 in ~/.claude/settings.json.",
// "permissions.allow has \"Bash(ls)\" in ~/web/.claude/settings.json.".
func Outcome(r confirm.Record) string {
	var cc stored.Claude
	var rec ccsettings.Record
	if json.Unmarshal([]byte(r.Content), &cc) != nil || json.Unmarshal([]byte(r.Details), &rec) != nil || rec.File == "" {
		return ""
	}
	key, file := rec.Path.String(), values.Home(rec.File)
	switch {
	case len(cc.Add) > 0:
		return fmt.Sprintf("%s has %s in %s.", key, asWritten(cc.Add), file)
	case len(cc.Drop) > 0:
		return fmt.Sprintf("%s no longer has %s in %s.", key, asWritten(cc.Drop), file)
	case cc.Revert != nil && !rec.Written.Present, cc.Revert == nil && cc.Remove:
		return fmt.Sprintf("%s is removed from %s.", key, file)
	case cc.Revert != nil:
		return fmt.Sprintf("%s is %s in %s.", key, rec.Written.Raw, file)
	}
	return fmt.Sprintf("%s is %s in %s.", key, cc.Value, file)
}

// ruleLists are the lists of permission rules, by the words for them: what one more
// rule does, and the name of the list.
var ruleLists = map[string]struct{ adds, after, name string }{
	"permissions.allow": {"Allow ", " without asking", "allow list"},
	"permissions.deny":  {"Refuse ", "", "deny list"},
	"permissions.ask":   {"Ask before ", "", "ask list"},
}

// rulesText names permission rules for a sentence: how many they are, and what they
// are of; names is "" where the count says it all.
func rulesText(items []json.RawMessage) (count, names string) {
	const every = "every command"
	commands, rules, wide, only := []string{}, []string{}, []string{}, true
	for _, it := range items {
		var rule string
		_ = json.Unmarshal(it, &rule)
		command, is := commandOf(rule)
		switch {
		case is && command == "":
			wide = append(wide, every)
			continue
		case is:
			commands = append(commands, values.ShownText(command))
		default:
			only = false
		}
		if isWide(rule) {
			wide = append(wide, values.Shown(it))
		} else {
			rules = append(rules, values.Shown(it))
		}
	}
	switch {
	case only && len(items) == 1 && len(wide) == 1:
		return every, ""
	case only:
		return values.Counted(len(items), [2]string{"command", "commands"}), values.NamesOf(wide, commands)
	}
	return values.Counted(len(items), [2]string{"tool use", "tool uses"}), values.NamesOf(wide, rules)
}

// isWide says whether a rule is of all that a tool can do, or a folder is all of the
// disk or the home folder: a sentence names it whatever else it leaves out.
func isWide(rule string) bool {
	_, in, of := strings.Cut(strings.TrimSuffix(rule, ")"), "(")
	if !of {
		in = rule
		if !strings.ContainsAny(rule, "/~") {
			return !strings.HasPrefix(rule, "mcp__") || strings.Count(rule, "__") < 2
		}
	}
	return strings.Trim(in, "/*~.:") == "" || values.Home(in) == "~"
}

// listNames names the items of a list for a sentence; for a list of permission rules
// what they cover, and what is wide first in a list of folders.
func listNames(key string, items []json.RawMessage) (count, names string) {
	if _, rules := ruleLists[key]; rules {
		return rulesText(items)
	}
	var wide, rest []string
	for _, it := range items {
		var s string
		if _ = json.Unmarshal(it, &s); key == "permissions.additionalDirectories" && isWide(s) {
			wide = append(wide, values.Shown(it))
		} else {
			rest = append(rest, values.Shown(it))
		}
	}
	return itemCount(items), values.NamesOf(wide, rest)
}

// droppedText says which items a list loses that is written anew; "" for none.
func droppedText(key string, before, after ccsettings.Value) string {
	was, _ := itemsIn(before)
	now, _ := itemsIn(after)
	gone := lacking(was, now)
	if len(gone) == 0 {
		return ""
	}
	count, names := listNames(key, gone)
	if names != "" {
		names = " (" + names + ")"
	}
	return ", dropping " + count + names
}

// groupText says what a group of settings holds once it is written: each member by
// its name, a short value and the rules of a permission list with it, and what goes.
func groupText(p ccsettings.Path, before, after ccsettings.Value) string {
	was, _ := membersOf(before)
	now, _ := membersOf(after)
	var first, rest, gone []string
	for _, name := range slices.Sorted(maps.Keys(now)) {
		v, key := memberOf(now, name), append(slices.Clone(p), name).String()
		_, rules := ruleLists[key]
		items, list := itemsIn(v)
		switch {
		case list && (rules || key == "permissions.additionalDirectories"):
			count, names := listNames(key, items)
			if names != "" {
				count += " (" + names + ")"
			}
			first = append(first, name+" "+count+droppedText(key, memberOf(was, name), v))
		case p.String() == "permissions" && !hasParts(v):
			first = append(first, name+" "+values.Shown(v.Raw))
		default:
			rest = append(rest, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(was)) {
		if !memberOf(now, name).Present {
			gone = append(gone, name)
		}
	}
	text := values.Counted(len(now), [2]string{"value", "values"}) + ": " + values.NamesOf(first, rest)
	if len(gone) > 0 {
		text += ", removing " + strings.Join(gone, ", ")
	}
	return text
}

// commandOf is the command that a rule of the command tool covers, without the mark
// that lets anything follow it: "ls" of Bash(ls:*). "" is every command.
func commandOf(rule string) (command string, ok bool) {
	if rule == "Bash" {
		return "", true
	}
	in, ok := strings.CutPrefix(rule, "Bash(")
	if !ok || !strings.HasSuffix(in, ")") {
		return "", false
	}
	in = strings.TrimSuffix(in, ")")
	if short, any := strings.CutSuffix(in, ":*"); any {
		in = short
	} else if short, any := strings.CutSuffix(in, " *"); any {
		in = short
	}
	if strings.Trim(in, "*") == "" {
		in = ""
	}
	return in, true
}

func withNames(sentence, names string) string {
	if names == "" {
		return sentence + "."
	}
	return sentence + ": " + names + "."
}

// itemsIn are the items of a list; false for a value that is none.
func itemsIn(v ccsettings.Value) ([]json.RawMessage, bool) {
	var out []json.RawMessage
	if !v.Present || json.Unmarshal(v.Raw, &out) != nil {
		return nil, false
	}
	return out, true
}

// Summary says in one sentence what a write does and where; in is
// Claude.in.
func Summary(w ccsettings.Write, in string) string {
	key := w.Path.String()
	switch rules, daily := ruleLists[key]; {
	case daily && w.Op == ccsettings.OpAddItem:
		count, names := rulesText(w.Items)
		return withNames(rules.adds+count+rules.after+" "+in, names)
	case daily && w.Op == ccsettings.OpRemoveItem:
		count, names := rulesText(w.Items)
		return withNames("Take "+count+" off the "+rules.name+" "+in, names)
	case daily && w.Op == ccsettings.OpRemove:
		return "Remove the " + rules.name + " " + in + "."
	case daily:
		if items, ok := itemsIn(w.After); ok && len(items) == 0 {
			return "Empty the " + rules.name + " " + in + droppedText(key, w.Before, w.After) + "."
		} else if ok {
			count, names := rulesText(items)
			return strings.TrimSuffix(withNames("Set the "+rules.name+" "+in+" to "+count, names), ".") + droppedText(key, w.Before, w.After) + "."
		}
	case key == "model" && w.Op == ccsettings.OpRemove:
		return "Remove the model setting " + in + "."
	case key == "model" && w.Op == ccsettings.OpSet:
		model, _ := values.Short(values.Shown(w.Value))
		return "Set the model to " + model + " for new sessions " + in + "."
	}
	var text string
	switch w.Op {
	case ccsettings.OpAddItem:
		count, names := listNames(key, w.Items)
		return withNames("Add "+count+" to "+key+" "+in, names)
	case ccsettings.OpRemoveItem:
		return withNames("Drop "+itemCount(w.Items)+" from "+key+" "+in, values.Names(Shown(w.Items)))
	case ccsettings.OpRemove:
		text = "Remove " + key + " " + in
	default:
		if group, ok := membersOf(w.After); ok && len(group) > 0 {
			return "Set " + key + " " + in + " to " + groupText(w.Path, w.Before, w.After) + "."
		}
		value, _ := values.Short(values.Shown(w.Value))
		text = "Set " + key + " to " + value + " " + in
	}
	if w.NoEffect != "" {
		text += ", where it has no effect"
	}
	return text + "."
}

// changedRows are the rows that say how the value at a key changes: the items of a
// list that come and go, the members of a group each by its own key, any other
// value with the one before. They name nothing that stays as it is.
func changedRows(p ccsettings.Path, before, after ccsettings.Value) []string {
	key := p.String()
	was, wasGroup := membersOf(before)
	now, nowGroup := membersOf(after)
	if (wasGroup || !before.Present) && (nowGroup || !after.Present) && len(was)+len(now) > 0 {
		all := maps.Clone(was)
		if all == nil {
			all = map[string]json.RawMessage{}
		}
		maps.Copy(all, now)
		var out []string
		for _, name := range slices.Sorted(maps.Keys(all)) {
			a, b := memberOf(was, name), memberOf(now, name)
			if !a.Equal(b) {
				out = append(out, changedRows(append(slices.Clone(p), name), a, b)...)
			}
		}
		return out
	}
	a, listed := itemsIn(before)
	b, lists := itemsIn(after)
	if listed && lists {
		var out []string
		if added := lacking(b, a); len(added) > 0 {
			out = append(out, "Add to "+key+": "+ItemsText(added))
		}
		if dropped := lacking(a, b); len(dropped) > 0 {
			out = append(out, "Drop from "+key+": "+ItemsText(dropped))
		}
		if len(out) == 0 {
			out = []string{key + ": the same items, in another order or number"}
		}
		return out
	}
	switch {
	case !after.Present:
		return []string{key + ": removed (now " + ValueText(before) + ")"}
	case !before.Present:
		return []string{key + ": " + ValueText(after) + " (not set now)"}
	}
	return []string{key + ": from " + ValueText(before) + " to " + ValueText(after)}
}

// ValueText is a value in a row: a list as its items.
func ValueText(v ccsettings.Value) string {
	if !v.Present {
		return "not set"
	}
	if items, ok := itemsIn(v); ok {
		if len(items) == 0 {
			return "an empty list"
		}
		return ItemsText(items)
	}
	return values.Shown(v.Raw)
}

func ItemsText(items []json.RawMessage) string { return strings.Join(Shown(items), ", ") }

func Shown(items []json.RawMessage) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = values.Shown(it)
	}
	return out
}

func itemCount(items []json.RawMessage) string {
	return values.Counted(len(items), [2]string{"item", "items"})
}

func membersOf(v ccsettings.Value) (map[string]json.RawMessage, bool) {
	var out map[string]json.RawMessage
	if !v.Present || json.Unmarshal(v.Raw, &out) != nil || out == nil {
		return nil, false
	}
	return out, true
}

func memberOf(m map[string]json.RawMessage, name string) ccsettings.Value {
	raw, ok := m[name]
	return ccsettings.Value{Present: ok, Raw: raw}
}

// lacking are the items of a that b does not have, each once.
func lacking(a, b []json.RawMessage) []json.RawMessage {
	var out []json.RawMessage
	in := func(list []json.RawMessage, it json.RawMessage) bool {
		return slices.ContainsFunc(list, func(o json.RawMessage) bool {
			return ccsettings.Value{Present: true, Raw: o}.Equal(ccsettings.Value{Present: true, Raw: it})
		})
	}
	for _, it := range a {
		if !in(b, it) && !in(out, it) {
			out = append(out, it)
		}
	}
	return out
}

// FileRow names the file of a write and what it is, where the reader needs to know:
// a new one, or a listed folder's shared file, which may be in its repository (the
// entry's is in the working folder nestbox made, never in one).
func FileRow(w ccsettings.Write, shared bool) string {
	var about []string
	if w.Creates {
		about = append(about, "new")
	}
	if shared {
		about = append(about, "shared, may be in its repository")
	}
	row := "File: " + values.Home(w.File.Path)
	if len(about) > 0 {
		row += " (" + strings.Join(about, "; ") + ")"
	}
	return row
}

// Rows are the rows of a write; sandbox is what the sandbox is now, for a
// change of it.
func Rows(cc stored.Claude, w ccsettings.Write, others []string, sandbox string) []string {
	out := []string{FileRow(w, cc.Target == "shared")}
	key := w.Path.String()
	switch w.Op {
	case ccsettings.OpAddItem, ccsettings.OpRemoveItem:
		out = append(out, ItemRows(w.Op == ccsettings.OpAddItem, key, Shown(w.Items), Shown(w.Left))...)
	default:
		out = append(out, changedRows(w.Path, w.Before, w.After)...)
	}
	if len(others) > 0 {
		out = append(out, "Also the file of: "+strings.Join(others, ", "))
	}
	if w.NoEffect != "" {
		out = append(out, "No effect: "+w.NoEffect)
	}
	if sandbox != "" {
		out = append(out, "Sandbox now: "+strings.TrimPrefix(sandbox, view.SandboxLabel))
	}
	return append(out, "Applies "+Timing(w.Path, w.Op)+".")
}

// Fits says whether a sentence is short enough to be read whole on a phone.
func Fits(sentence string) bool { return utf8.RuneCountInString(sentence) <= 120 }

// Permission says what a write does to a setting of the permissions, for a
// sentence.
func Permission(w ccsettings.Write) string {
	key := w.Path.String()
	named := func(items []json.RawMessage) string {
		count, names := listNames(key, items)
		if names != "" {
			count += " (" + names + ")"
		}
		return count
	}
	switch w.Op {
	case ccsettings.OpAddItem:
		return "adds " + named(w.Items)
	case ccsettings.OpRemoveItem:
		return "drops " + named(w.Items)
	case ccsettings.OpRemove:
		if items, ok := itemsIn(w.Before); ok && len(items) > 0 {
			return "taken out with " + named(items)
		}
		return "taken out"
	}
	if group, ok := membersOf(w.After); ok && len(group) > 0 {
		return "to " + groupText(w.Path, w.Before, w.After)
	}
	if items, ok := itemsIn(w.After); ok {
		return "to " + named(items) + droppedText(key, w.Before, w.After)
	}
	value, _ := values.Short(values.Shown(w.Value))
	return "to " + value
}

// Items says in a row which items a change adds or drops.
func Items(add bool, did []string) string {
	if add {
		return "add " + strings.Join(did, ", ")
	}
	return "drop " + strings.Join(did, ", ")
}

// CellNow is Cell for a value that nobody was shown: "" for a list or a group, since
// what somebody else put into it may be a secret.
func CellNow(v ccsettings.Value) string {
	if hasParts(v) {
		return ""
	}
	return Cell(v)
}

// Cell is a value in one word or as JSON, "-" for none.
func Cell(v ccsettings.Value) string {
	if !v.Present {
		return "-"
	}
	return values.Cell(v.Raw)
}

// ItemRows name the items that a change adds or drops, and those it leaves out.
func ItemRows(add bool, key string, did, left []string) []string {
	verb := "Drop from "
	if add {
		verb = "Add to "
	}
	out := []string{verb + key + ": " + strings.Join(did, ", ")}
	if len(left) > 0 {
		out = append(out, LeftOut(add, left))
	}
	return out
}

// LeftOut names the items that a change does not add, or drop, since they are there
// already, or are not there.
func LeftOut(add bool, left []string) string {
	if add {
		return "There already, left out: " + strings.Join(left, ", ")
	}
	return "Not there, left out: " + strings.Join(left, ", ")
}
