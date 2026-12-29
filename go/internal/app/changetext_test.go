package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"nestbox/internal/api"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

// A change has one text, whoever asks for it: the answer to the session that
// proposes it holds the text that a terminal states, word for word, and that text is
// summary, its first line, is what the session confirms with. It holds no id of the
// change itself and no line in the manner of a difference, which an app folds.
func TestAChangeHasOneTextForASessionAndATerminal(t *testing.T) {
	t.Parallel()
	lay := atHome(t)
	if err := os.MkdirAll(filepath.Join(lay.Home, "site"), 0o700); err != nil {
		t.Fatal(err)
	}
	convertData(t, newSwitching(lay))
	w := startCoreAt(t, lay, soonAfter)
	quiet(t, w)
	var waiting change.ListReply
	if err := json.Unmarshal(asked(t, w, coredecl.OpList, change.ListArgs{}).Data, &waiting); err != nil {
		t.Fatal(err)
	}
	for _, c := range waiting.Changes {
		asked(t, w, coredecl.OpReject, change.IDArgs{ID: c.ID})
		quiet(t, w)
	}
	terminal := func(op string, args any) (p change.Proposed) {
		t.Helper()
		req, err := api.NewRequest(op, "", args)
		if err != nil {
			t.Fatal(err)
		}
		req.TTY = true
		w.Request(coretest.Terminal(), req, func(r api.Response) {
			if !r.OK || json.Unmarshal(r.Data, &p) != nil {
				t.Errorf("%s: %+v", op, r.Error)
			}
		})
		quiet(t, w)
		return p
	}
	check := func(name, text string, p change.Proposed) {
		t.Helper()
		if shown := terminal(coredecl.OpDisplay, change.IDArgs{ID: p.ID}).Statement; text == "" || shown != text {
			t.Errorf("%s: a terminal states\n%s\nthe text is\n%s", name, shown, text)
		}
		if rec := recordOf(t, w, p.ID); rec.Statement != text || rec.What == "" || strings.Contains(rec.What, "\n") {
			t.Errorf("%s: the record has %q and\n%s", name, rec.What, rec.Statement)
		}
		if strings.Contains(text, p.ID) {
			t.Errorf("%s: its id in\n%s", name, text)
		}
		summary, rows := confirm.Split(text)
		if n := utf8.RuneCountInString(summary); n > 130 || strings.Contains(summary, "\n") {
			t.Errorf("%s: a summary of %d characters: %s", name, n, summary)
		}
		for i, l := range rows {
			if l == "" || strings.ContainsAny(l[:1], " +-") || strings.ContainsAny(l, "{}") || !strings.Contains(l, ": ") && !strings.HasPrefix(l, "Applies ") {
				t.Errorf("%s: row %d is %q", name, i, l)
			}
		}
		t.Logf("%s\n%s", name, text)
	}
	for _, c := range []struct{ kind, content string }{
		{"setting", `{"key":"backup.destination","value":"/srv/backups"}`},
		{"setting", `{"key":"entry.permission_mode","value":"dontAsk"}`},
		{"claude_setting", `{"target":"shared","folder":"web","key_path":"permissions.allow","add":"Bash(ls)"}`},
		{"claude_setting", `{"target":"user","key_path":"permissions.allow","add":["Bash(ls:*)","Bash(cat:*)","Bash(git status:*)"]}`},
		{"claude_setting", `{"target":"user","key_path":"env","value":{"A":"x","B":"y"}}`},
		{"claude_setting", `{"target":"local","folder":"web","key_path":"sandbox.enabled","value":true}`},
		{"claude_setting", `{"target":"entry","key_path":"permissions.defaultMode","value":"auto"}`},
		{"setting", `{"key":"blacklist.flags","add":["--a","--b"]}`},
		{"setting", `{"key":"folder.capacity","folder":"web","value":"4"}`},
		{"settings", `{"changes":[{"key":"blacklist.flags","add":"--c"},{"target":"user","key_path":"model","value":"opus"}]}`},
		{"settings", `{"changes":[{"key":"usage.interval","value":"20m"},{"folder":"web","key_path":"model","value":"sonnet"}]}`},
		{"folder_add", `{"path":"` + lay.Home + `/site"}`},
		{"folder_state", `{"folder":"docs","state":"disabled"}`},
		{"folder_state", `{"folder":"lab","state":"enabled"}`},
		{"folder_remove", `{"folder":"docs"}`},
		{"folder_expiry", `{"folder":"notes","at":"30d","action":"disable"}`},
		{"inbox_delete", `{"id":"msg-01MAW3NGQDSQ3C1W70VHTM4ZNR"}`},
		{"blocked_delete", `{"id":"blk-562dc64b"}`},
	} {
		name := c.kind + " " + c.content
		var answer string
		if r := askedByEntry(t, w, coredecl.ToolPropose, change.ProposeArgs{Kind: c.kind, Content: json.RawMessage(c.content)}); !r.OK || json.Unmarshal(r.Data, &answer) != nil {
			t.Errorf("%s: %+v", name, r.Error)
			continue
		}
		// Its id and state, the text, what to do with it.
		head, rest, _ := strings.Cut(answer, "\n\n")
		text, then, ok := strings.Cut(rest, "\n\nNow use changes_confirm with id chg-")
		if summary, _ := confirm.Split(text); !ok || !strings.Contains(then, "the line that begins ") || !strings.HasPrefix(summary, begun(then)) {
			t.Errorf("%s: the answer is\n%s", name, answer)
			continue
		}
		id, _, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(head, "ID:")), "\n")
		check(name, text, change.Proposed{RecordReply: change.RecordReply{ID: id}})
		asked(t, w, coredecl.OpReject, change.IDArgs{ID: id})
		quiet(t, w)

		own := terminal(c.kind, json.RawMessage(c.content))
		check(name+", by command", own.Statement, own)
		if r := askedByEntry(t, w, coredecl.ToolConfirm, change.ConfirmArgs{ID: own.ID, Description: own.Statement + " And more."}); r.OK || r.Error.Code != "description_mismatch" {
			t.Errorf("%s: confirmed with another text: %+v", name, r.Error)
		}
		if r := askedByEntry(t, w, coredecl.ToolConfirm, change.ConfirmArgs{ID: own.ID, Description: summaryOf(own)}); !r.OK {
			t.Errorf("%s: %+v", name, r.Error)
		}
	}
}

func summaryOf(p change.Proposed) string {
	s, _ := confirm.Split(p.Statement)
	return s
}

// begun is how the line begins that the answer to a proposal names.
func begun(then string) string {
	_, after, _ := strings.Cut(then, "the line that begins ")
	line, _, _ := strings.Cut(after, ", alone")
	return strings.Trim(line, `"'`)
}
