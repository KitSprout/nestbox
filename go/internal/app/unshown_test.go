package app

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
)

// unshownOf stands in for the launch module: late says whose service was started before
// messages came into the folder's sessions.
func unshownOf(c core.Core, late func(folder string) bool) core.Unshown {
	now := func() []string {
		return slices.DeleteFunc([]string{"docs", core.EntryFolder, "git"}, func(f string) bool { return !late(f) || !records.DeliveryOf(c, f).Brings })
	}
	return core.Unshown{Now: now, Says: func(folders []string) string {
		wait := slices.DeleteFunc(now(), func(f string) bool { return !slices.Contains(folders, f) })
		if len(wait) == 0 {
			return ""
		}
		return "Must restart: " + strings.Join(wait, ", ") + "."
	}}
}

// Whoever has messages come into a folder's sessions is told in that answer that the folder
// must restart before the user is shown them, and by no other change.
func TestTheChangeThatBringsMessagesInNamesTheFoldersThatMustRestart(t *testing.T) {
	p := place(t, "", "-", "-")
	p.late = map[string]bool{"git": true, "docs": true, core.EntryFolder: true}
	says := func(what, shown, want string) {
		t.Helper()
		_, got, _ := strings.Cut(shown, "Must restart: ")
		got, _, _ = strings.Cut(got, ".")
		if got != want {
			t.Errorf("%s: %q must restart, want %q:\n%s", what, got, want, shown)
		}
	}
	run := func(answer, command, want string) {
		t.Helper()
		code, left, all := p.run(answer, asShell(command)...)
		if code != 0 {
			t.Fatalf("%s: %d\n%s", command, code, all)
		}
		says(command, left, want)
	}
	p.carries(t, "ci")
	// An extension's messages, as its menu has them come in: the edits stand in the host's
	// list, which every folder goes by here, and the reply gives that sentence by itself.
	comes := func(way, want string) {
		t.Helper()
		var d extform.DeliveryReply
		p.Decode(p.Call(coretest.Terminal(), true, extform.OpDelivery, extform.DeliveryArgs{Extension: "ci", Folders: []string{"git"}, Had: []string{"git", "docs"},
			Shown: &extform.DeliveryShown{DeliveryWay: extform.DeliveryWay{Way: way}, Picked: []string{"way"}}}), &d)
		var made change.Proposed
		p.Decode(p.Call(coretest.Terminal(), true, changes.KindMany, map[string]any{"changes": d.Edits}), &made)
		unshown := made.Unshown
		if made.NeedsConfirm {
			var s change.StateReply
			p.Decode(p.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: made.ID}), &s)
			unshown = s.Unshown
			says("its outcome", s.Outcome, want)
		}
		says("an extension's with "+way, unshown, want)
		if want == "" && unshown != "" {
			t.Errorf("%s: %q", way, unshown)
		}
	}
	comes("next_turn", "docs, entry, git")
	first := p.records(t)[0].ID
	comes("automatic", "")
	comes("manual", "")
	// One folder's list, then what brings in more there, then another's.
	run("y\n", `settings set folder.deliver '[{way = "next_turn"}]' --folder git`, "git")
	run("y\n", `settings set folder.deliver '[{way = "automatic"}]' --folder git`, "")
	run("y\n", `settings set folder.deliver '[{way = "manual"}]' --folder docs`, "")
	run("y\n", `settings set entry.deliver '[{way = "next_turn"}]'`, "entry")
	run("y\n", `settings set inbox.capacity 500`, "")
	run("y\n", `settings set entry.deliver '[]'`, "")
	// What is undone brings them in again.
	run("y\n", "changes revert "+p.records(t)[0].ID, "entry")
	// A session's own request.
	p.sessions[4].Active = true
	r := p.Tool("docs", "cse_d1", inbox.OpSubscribe, json.RawMessage(`{"items": [{"way": "next_turn"}]}`))
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	p.Settle()
	run("y\n", "changes confirm "+p.records(t)[0].ID, "docs")
	// What restarted since is named no more, whichever change is looked at.
	p.late = map[string]bool{"docs": true}
	for _, c := range p.records(t) {
		if c.ID == first {
			run("", "changes show "+first, "")
		}
	}
	// An edit by hand, confirmed for another setting in it.
	run("y\n", `settings set folder.deliver '[]' --folder docs`, "")
	run("y\n", `settings set defaults.deliver '[]'`, "")
	file := p.Layout.FolderSettings()
	at := strings.LastIndex(p.file(t, file), "deliver = []")
	if err := os.WriteFile(file, []byte(p.file(t, file)[:at]+"deliver = [{ way = \"next_turn\" }]\nmessaging = { scope = \"folder\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.Advance(time.Minute)
	run("y\n", "changes confirm "+p.records(t)[0].ID, "docs")
}
