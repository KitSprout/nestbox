package wording

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/stored"
)

func val(s string) ccsettings.Value {
	return ccsettings.Value{Present: s != "", Raw: json.RawMessage(s)}
}

// The rules of permission are named by what they are of, with the count, and never
// for less than they cover.
func TestPermissionRulesAreNamedByWhatTheyCover(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ rules, count, names string }{
		{`["Bash(ls:*)","Bash(cat *)","Bash(git status)"]`, "3 commands", "ls, cat, git status"},
		{`["Bash(ls*)"]`, "1 command", "ls*"},
		{`["Bash(git * main)"]`, "1 command", "git * main"},
		{`["Bash"]`, "every command", ""},
		{`["Bash(*)"]`, "every command", ""},
		{`["Bash(:*)"]`, "every command", ""},
		{`["Bash(ls:*)","Bash"]`, "2 commands", "every command, ls"},
		{`["Bash(*)","WebFetch(domain:a.example)"]`, "2 tool uses", "every command, WebFetch(domain:a.example)"},
		{`["Bash(ls:*)","Read(./src/**)"]`, "2 tool uses", "Bash(ls:*), Read(./src/**)"},
		{`["Bash(echo a, b)"]`, "1 command", `"echo a, b"`},
		{`["Bash(ls)\nFile: another"]`, "1 tool use", `"Bash(ls)\nFile: another"`},
		{`["Bash(a\nb)"]`, "1 command", `"a\nb"`},
		{`["Bash(` + strings.Repeat("a", 90) + `)","Bash(b)","Bash(c)"]`, "3 commands", strings.Repeat("a", 90) + " and 2 more"},
	} {
		var items []json.RawMessage
		if err := json.Unmarshal([]byte(strings.ReplaceAll(c.rules, "\n", `\n`)), &items); err != nil {
			t.Fatal(err)
		}
		if count, names := rulesText(items); count != c.count || names != c.names {
			t.Errorf("%s: %q, %q", c.rules, count, names)
		}
	}
}

func TestTheSummaryOfAWriteSaysWhatItDoesAndWhere(t *testing.T) {
	t.Parallel()
	work, user := stored.Claude{Target: "shared", Folder: "work"}, stored.Claude{Target: "user"}
	for _, c := range []struct {
		cc     stored.Claude
		others []string
		w      ccsettings.Write
		want   string
	}{
		{user, nil, ccsettings.Write{Path: ccsettings.Path{"permissions", "allow"}, Op: ccsettings.OpAddItem, Items: []json.RawMessage{json.RawMessage(`"Bash"`)}}, "Allow every command without asking in every folder."},
		{work, nil, ccsettings.Write{Path: ccsettings.Path{"permissions", "deny"}, Op: ccsettings.OpAddItem, Items: []json.RawMessage{json.RawMessage(`"Bash(rm:*)"`)}}, "Refuse 1 command in the folder work: rm."},
		{work, nil, ccsettings.Write{Path: ccsettings.Path{"permissions", "ask"}, Op: ccsettings.OpRemoveItem, Items: []json.RawMessage{json.RawMessage(`"WebFetch"`)}}, "Take 1 tool use off the ask list in the folder work: WebFetch."},
		{work, []string{"api"}, ccsettings.Write{Path: ccsettings.Path{"permissions", "allow"}, Op: ccsettings.OpSet, After: val(`["Bash(ls)","Bash(cat)"]`)}, "Set the allow list in the folders work and api to 2 commands: ls, cat."},
		{work, nil, ccsettings.Write{Path: ccsettings.Path{"permissions", "allow"}, Op: ccsettings.OpAddItem, Items: []json.RawMessage{json.RawMessage(`"Bash(ls:*)"`), json.RawMessage(`"Bash(cat:*)"`), json.RawMessage(`"Bash(git status:*)"`)}}, "Allow 3 commands without asking in the folder work: ls, cat, git status."},
		{work, nil, ccsettings.Write{Path: ccsettings.Path{"availableModels"}, Op: ccsettings.OpRemoveItem, Items: []json.RawMessage{json.RawMessage(`"a"`), json.RawMessage(`"b"`)}}, "Drop 2 items from availableModels in the folder work: a, b."},
		{work, nil, ccsettings.Write{Path: ccsettings.Path{"permissions", "deny"}, Op: ccsettings.OpSet, After: val(`[]`)}, "Empty the deny list in the folder work."},
		{user, nil, ccsettings.Write{Path: ccsettings.Path{"permissions", "deny"}, Op: ccsettings.OpRemove}, "Remove the deny list in every folder."},
		{user, nil, ccsettings.Write{Path: ccsettings.Path{"model"}, Op: ccsettings.OpSet, Value: json.RawMessage(`"opus"`)}, "Set the model to opus for new sessions in every folder."},
		{stored.Claude{Target: "entry"}, nil, ccsettings.Write{Path: ccsettings.Path{"model"}, Op: ccsettings.OpRemove}, "Remove the model setting in the entry."},
		{work, nil, ccsettings.Write{Path: ccsettings.Path{"hooks"}, Op: ccsettings.OpSet, After: val(`{"b":1,"a":2}`)}, "Set hooks in the folder work to 2 values: a, b."},
		{work, nil, ccsettings.Write{Path: ccsettings.Path{"language"}, Op: ccsettings.OpSet, Value: json.RawMessage(`"` + strings.Repeat("x", 61) + `"`)}, "Set language to a value of 61 characters in the folder work."},
		{work, nil, ccsettings.Write{Path: ccsettings.Path{"permissions", "defaultMode"}, Op: ccsettings.OpSet, Value: json.RawMessage(`"auto"`), NoEffect: "x"}, "Set permissions.defaultMode to auto in the folder work, where it has no effect."},
	} {
		if got := Summary(c.w, In(c.cc, c.others)); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

// The value that a revert puts back is named where it is one value; a list or a group
// can hold more than what changes.
func TestTheSummaryOfARevertNamesNoPartThatStays(t *testing.T) {
	t.Parallel()
	for before, want := range map[string]string{
		`"opus"`:                "Put k back to opus in every folder.",
		"":                      "Remove k again in every folder.",
		`{"TOKEN":"s","A":"x"}`: "Put k back as it was before in every folder.",
		`["a","b"]`:             "Put k back as it was before in every folder.",
	} {
		if got := RevertSummary("k", "in every folder", val(before), false); got != want {
			t.Errorf("%s: %q, want %q", before, got, want)
		}
	}
	if got := RevertSummary("k", "in every folder", val("1"), true); got != "Put k back to 1 in every folder, though it was changed since." {
		t.Errorf("%q", got)
	}
}

// The rows name what comes, goes and changes, each member of a group by its key, and
// nothing that stays: a value beside it may be a secret.
func TestTheRowsOfAChangedValueNameOnlyWhatChanges(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		before, after string
		want          []string
	}{
		{"", `30`, []string{"k: 30 (not set now)"}},
		{`"a"`, `"b"`, []string{"k: from a to b"}},
		{`true`, "", []string{"k: removed (now true)"}},
		{`["a","b"]`, `["b","c"]`, []string{"Add to k: c", "Drop from k: a"}},
		{`["a","b"]`, `["b","a"]`, []string{"k: the same items, in another order or number"}},
		{"", `[]`, []string{"k: an empty list (not set now)"}},
		{`{"TOKEN":"secret","A":"x"}`, `{"TOKEN":"secret","A":"y","b.c":[1]}`, []string{"k.A: from x to y", `k."b.c": 1 (not set now)`}},
		{`{"TOKEN":"secret","A":"x"}`, `{"TOKEN":"secret"}`, []string{"k.A: removed (now x)"}},
		{"", `{"A":{"B":"x"}}`, []string{"k.A.B: x (not set now)"}},
		{`{"A":1}`, `"off"`, []string{`k: from {"A":1} to off`}},
	} {
		if got := changedRows(ccsettings.Path{"k"}, val(c.before), val(c.after)); !slices.Equal(got, c.want) {
			t.Errorf("%s to %s: %q", c.before, c.after, got)
		}
	}
}
