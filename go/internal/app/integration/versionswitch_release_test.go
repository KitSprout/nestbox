package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/app"
	"nestbox/internal/claudecli"
	"nestbox/internal/coretest/formone"
	"nestbox/internal/fakerelease"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// keepDataAtStart has the program of the version before copy the stored data
// once, before it starts as role, and gives the function that waits for that
// copy and reads it: a warden that runs again writes into the data at once.
// Meanwhile a script lies in the program's place, which the new version takes for
// a damaged one of the version before. That does no harm here: the stand-in
// release site has none of that version to repair it with.
func (o *older) keepDataAtStart(role string) (kept func() map[string]string) {
	o.t.Helper()
	exe, dir := o.p.layout(o.home).NestboxExe(oldVersion), filepath.Join(o.home, "kept")
	q := shellQuote
	script := "#!/bin/sh\n[ \"$1\" = " + role + " ] || exec " + q(exe+".own") + " \"$@\"\n" +
		"mkdir " + q(dir+".new") + "\ncp -Rp " + q(o.data("state")) + " " + q(o.data("config")) + " " + q(o.data("extensions")) + " " + q(dir+".new") + "\n" +
		"mv " + q(dir+".new") + " " + q(dir) + "\nmv -f " + q(exe+".own") + " " + q(exe) + "\nexec " + q(exe) + " \"$@\"\n"
	if err := os.WriteFile(exe+".new", []byte(script), 0o755); err != nil {
		o.t.Fatal(err)
	}
	if err := os.Link(exe, exe+".own"); err != nil {
		o.t.Fatal(err)
	}
	if err := os.Rename(exe+".new", exe); err != nil {
		o.t.Fatal(err)
	}
	return func() map[string]string {
		o.t.Helper()
		if !eventually(func() bool { _, err := os.Stat(dir); return err == nil }) {
			o.t.Fatalf("the version before never started its %s\n%s", role, o.logLines("switch.", "keeper."))
		}
		return storedIn(o.t, dir)
	}
}

// ofTheRelease makes the little that is stored before the first install anew in
// the form of the release before: what install had done, and host.toml.
func ofTheRelease(t *testing.T, lay layout.Layout) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT name, value FROM setup_steps`)
	if err != nil {
		t.Fatal(err)
	}
	steps := map[string]string{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			t.Fatal(err)
		}
		steps[name] = value
	}
	if err := errors.Join(rows.Err(), db.Close()); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{lay.DB(), lay.DB() + "-wal", lay.DB() + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	old := formone.Open(t, lay, realClock, app.Declarations())
	for name, value := range steps {
		if err := old.Tx(context.Background(), func(tx *store.Tx) error {
			_, err := tx.Exec(`INSERT INTO setup_steps (name, value, at) VALUES (?, ?, 0)`, name, value)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lay.HostSettings(), []byte(strings.Replace(hostSettings, "schema = 2", "schema = 1", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// olderClaude is a Claude Code that the release before still starts services
// with and this version does not.
const olderClaude = "2.1.330"

// onOlderClaude changes what install recorded, before anything has read it, so
// that the host runs olderClaude.
func onOlderClaude(t *testing.T, lay layout.Layout) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE setup_steps SET value = replace(value, ?, ?) WHERE name = 'claude:info'`, activeClaude, olderClaude)
	if err := errors.Join(err, db.Close(), os.Rename(filepath.Dir(lay.ClaudeExe(activeClaude)), filepath.Dir(lay.ClaudeExe(olderClaude)))); err != nil {
		t.Fatal(err)
	}
}

// A host of the release before whose Claude Code is too old for this version:
// its own update run takes a newer Claude Code first, so that no service stays
// down after the switch.
func TestTheReleaseBeforeTakesANewerClaudeCodeWithThisOne(t *testing.T) {
	before := releaseProgram(t)
	scenario(t)
	o := olderOf(t, before, func(lay layout.Layout) {
		onOlderClaude(t, lay)
		ofTheRelease(t, lay)
	})
	var site *fakerelease.ClaudeSite
	func() {
		o.sys.mu.Lock() // its loop reads the variables set here when it starts the system service
		defer o.sys.mu.Unlock()
		site, _ = claudeSite(t, o.host)
	}()
	site.SetChannel("latest", olderClaude)
	o.released(claudecli.MinVersion.String())
	runs := func(want string) {
		t.Helper()
		info, err := proc.System().Get(o.running()["entry"].PID)
		if err != nil || filepath.Base(filepath.Dir(info.Exe)) != want {
			t.Errorf("the service runs %q, want Claude Code %s (%v)\n%s", info.Exe, want, err, o.logLines("claudever", "service."))
		}
	}
	site.SetChannel("latest", nextClaude)
	o.updateRun("Updating Claude Code first: nestbox " + newVersion + " needs " + claudecli.MinVersion.String() + " or newer.")
	if !eventually(func() bool { return o.journal() != nil }) {
		t.Fatalf("no switch began\n%s", o.logLines("selfupdate", "claudever"))
	}
	o.wantResult(o.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.onlineOn(newVersion)
	runs(nextClaude)
	if ev := o.command("events", "--all", "--json"); ev.code != 0 || strings.Contains(ev.stdout, "claude_unavailable") {
		t.Errorf("a service had no usable Claude Code: %s", ev)
	}
	o.sys.down()
}

// The program of the release before, built from its tag, goes to this one by
// its own update run, its services running. First no service comes online on this
// version: everything goes back, and that release runs on the data it had, byte
// for byte. Asked again it switches, and what it had stored is there. From here
// a journal that puts the copy back brings the host to that release again.
func TestTheReleaseBeforeSwitchesToThisOneAndComesBack(t *testing.T) {
	before := releaseProgram(t) // alone, not beside scenarios whose waits are real time
	scenario(t)
	o := olderOf(t, before, func(lay layout.Layout) { ofTheRelease(t, lay) }, "web", "docs", "off")
	lay := o.p.layout(o.home)
	addCI(t, o)
	o.confirmAtTerminal("disable", "off", "--now")
	if !eventually(func() bool { _, on := o.running()["off"]; return !on }) {
		t.Fatalf("the folder turned off still runs\n%s", o.logLines(`"off"`))
	}
	o.folders = []string{"web", "docs"}
	o.released("")
	send := func(tool, body string) string {
		t.Helper()
		id := fmt.Sprintf("s-%d", dropSeq.Add(1))
		hookAs(t, o.session, o.pids["web"], "SessionStart", id)
		out, isErr := toolText(t, ask(t, o.session, o.pids["web"], "send-"+id, call(1, tool, map[string]any{"to": "docs", body: "look at the logs"}))[1])
		if msg := reMsg.FindString(out); msg != "" && !isErr {
			return msg
		}
		t.Fatalf("send: %s", out)
		return ""
	}
	settings, err := os.ReadFile(lay.HostSettings())
	if err != nil || !strings.HasPrefix(string(settings), "schema = 1\n# my host\n") {
		t.Fatalf("the settings of the release before: %v\n%s", err, settings)
	}
	first := send("send", "body")
	// has checks what the host had, on the version v.
	has := func(v string, messages ...string) {
		t.Helper()
		o.onlineOn(v)
		doc, _, _ := o.statusJSON()
		if f := folderStatus(doc, "off"); f == nil || f["state"] != "disabled" {
			t.Errorf("on %s the folder turned off is %v", v, f)
		}
		for _, id := range messages {
			if s := o.inboxState(id); s != "unread" {
				t.Errorf("on %s the message that waited is %q", v, s)
			}
		}
		want := string(settings)
		if v == newVersion {
			want = strings.Replace(want, "schema = 1", "schema = 2", 1)
		}
		if b, _ := os.ReadFile(lay.HostSettings()); string(b) != want {
			t.Errorf("on %s host.toml is\n%s", v, b)
		}
		if r := o.command("extensions"); !strings.Contains(r.stdout, "ci") {
			t.Errorf("on %s the extension is gone: %s", v, r)
		}
	}

	o.touch(o.refuse())
	o.steerSwitch("backup/copying the files hold")
	o.updateRun()
	o.waitHeld()
	o.sameServices("while the data is saved")
	want := o.stored() // no warden runs
	kept := o.keepDataAtStart("keeper")
	j := o.journal()
	o.steerSwitch("")
	r := o.wantResult(j.ID, switchlog.OutcomeReturned, switchlog.StageStart, "start_failed")
	o.sameData("after the way back", want, kept())
	has(oldVersion, first)
	said := fmt.Sprintf("nestbox %s (the switch to %s failed: start, start_failed)\n", oldVersion, newVersion)
	if v := o.command("version"); v.stdout != said {
		t.Errorf("version says %q (%s), want %q", v.stdout, r.Detail, said)
	}
	if !eventually(func() bool { return len(o.recordedEvents("nestbox_rolled_back")) == 1 }) {
		t.Errorf("the way back is not told: %s", o.command("events", "--all"))
	}
	o.look()
	second := send("send", "body")

	if err := os.Remove(o.refuse()); err != nil {
		t.Fatal(err)
	}
	o.updateRun()
	j = o.journal()
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.startedOnceOn(newVersion)
	has(newVersion, first, second)
	if says := o.updateSays(); !strings.Contains(says, "; switched from "+oldVersion+" on ") {
		t.Errorf("update says %q", says)
	}
	if n := len(o.openEvents("nestbox_update_waiting")); n != 0 {
		t.Errorf("%d notices are open", n)
	}
	lost := send("inbox_send", "text")

	back := &switchlog.Journal{ID: switchlog.NewID(realClock.Now(), oldVersion), Caller: switchlog.CallerInstall, Kind: switchlog.KindRestore,
		From: newVersion, To: oldVersion, OnFailure: switchlog.OnFailureReport, Set: j.Set}
	back.Begin(switchlog.StageBackup, realClock.Now())
	o.writeJournal(back)
	o.handOver()
	o.wantResult(back.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	has(oldVersion, first, second)
	if r := o.command("inbox", "read", lost); r.code == 0 {
		t.Errorf("a message of after the copy is there: %s", r)
	}
	o.sys.down()
}
