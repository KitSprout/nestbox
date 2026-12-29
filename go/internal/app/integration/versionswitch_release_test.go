package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/app"
	"nestbox/internal/coretest/formone"
	"nestbox/internal/fakerelease"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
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

// releaseOnOlderClaude is a host of the release before that runs olderClaude,
// with a Claude Code release site that has nothing newer yet.
func releaseOnOlderClaude(t *testing.T, before string, folders ...string) (*older, *fakerelease.ClaudeSite) {
	t.Helper()
	o := olderOf(t, before, func(o *older) {
		o.siteEnv = quietClaudeSite(t, olderClaude)
		onOlderClaude(t, o.p.layout(o.home))
		ofTheRelease(t, o.p.layout(o.home))
	}, folders...)
	return o, o.claudeSite(olderClaude)
}

// claudeSite gives the running host a Claude Code release site whose latest
// version is inUse, from the next start of the system service on.
func (o *older) claudeSite(inUse string) *fakerelease.ClaudeSite {
	o.t.Helper()
	o.sys.mu.Lock() // its loop reads the variables set here when it starts the system service
	defer o.sys.mu.Unlock()
	site, _ := claudeSite(o.t, o.host)
	site.SetChannel("latest", inUse)
	return site
}

// onClaude fails unless every folder's service runs that Claude Code and no
// version was rolled back.
func (o *older) onClaude(want string) {
	o.t.Helper()
	for f, r := range o.running() {
		info, err := proc.System().Get(r.PID)
		if err != nil || filepath.Base(filepath.Dir(info.Exe)) != want {
			o.t.Errorf("%s runs %q, want Claude Code %s (%v)\n%s", f, info.Exe, want, err, o.logLines("claude.", "service."))
		}
	}
	if ev := o.recordedEvents("version_rolled_back"); len(ev) != 0 {
		o.t.Errorf("a version was rolled back: %v", ev)
	}
}

// A host of the release before whose Claude Code is too old for this version,
// brought to it without a newer one: no service starts, status and an event say why, and the update that the event
// names brings every service online at the first try.
func TestTheUpdateNamedOnAHostBelowTheMinimumBringsEveryServiceOnline(t *testing.T) {
	before := releaseProgram(t)
	scenario(t)
	o, site := releaseOnOlderClaude(t, before, "web")
	o.hurry()
	o.released("") // a release that says nothing of Claude Code: the switch goes ahead
	o.updateRun()()
	if !eventually(func() bool { return o.journal() != nil }) {
		t.Fatalf("no switch began\n%s", o.logLines("nestbox."))
	}
	o.wantResult(o.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	if !eventually(func() bool {
		doc, _, ok := o.statusJSON()
		for _, f := range []string{"entry", "web"} {
			s := folderStatus(doc, f)
			ok = ok && s != nil && s["state"] == "needs_action" && s["reason"] == "claude_unavailable"
		}
		return ok
	}) {
		t.Fatalf("status does not say that the services wait for a Claude Code: %s", o.command("status"))
	}
	if n := len(o.running()); n != 0 {
		t.Errorf("%d services run below the minimum", n)
	}
	if ev := o.command("events"); !strings.Contains(unwrapped(ev.stdout), "nestbox update") {
		t.Errorf("no event says what to do: %s", ev)
	}

	site.SetChannel("latest", nextClaude)
	out, code := o.onTerminal("update")
	if code != 0 {
		t.Fatalf("the update: exit %d\n%s", code, out)
	}
	o.onlineOn(newVersion)
	o.onClaude(nextClaude)
	if n := len(o.openEvents("claude_unavailable")); n != 0 {
		t.Errorf("%d events are open", n)
	}
	o.sys.down()
}

// The program of the release before, built from its tag, goes to this one by
// its own nestbox update, its services running. First no service comes online on this
// version: everything goes back, and that release runs on the data it had, byte
// for byte. Asked again it switches, and what it had stored is there. An install of
// that release puts the copy back once it is confirmed and brings the host to it again.
func TestTheReleaseBeforeSwitchesToThisOneAndComesBack(t *testing.T) {
	before := releaseProgram(t) // alone, not beside scenarios whose waits are real time
	scenario(t)
	o := olderOf(t, before, func(o *older) { ofTheRelease(t, o.p.layout(o.home)) }, "web", "docs", "off")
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
			// To a folder and to none of its sessions: nobody gets it by itself now.
			if s := o.inboxState(id); s != map[bool]string{true: "unclaimed", false: "unread"}[v == newVersion] {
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
	o.updateRun()()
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
	if v := o.command("version"); !strings.HasPrefix(v.stdout, said) {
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
	o.updateRun()()
	j = o.journal()
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.startedOnceOn(newVersion)
	has(newVersion, first, second)
	if says := o.updateSays(); !strings.Contains(says, "last switch: "+oldVersion+" to "+newVersion+", ") {
		t.Errorf("update says %q", says)
	}
	if n := len(o.openEvents("nestbox_update_waiting")); n != 0 {
		t.Errorf("%d notices are open", n)
	}
	lost := send("inbox_send", "text")

	b, err := os.ReadFile(before)
	if err != nil {
		t.Fatal(err)
	}
	site := fakerelease.NewNestbox(t)
	site.PublishInfo(releases.Info{Version: oldVersion, MinimumCompatible: oldVersion, ConvertsFrom: oldVersion,
		Reads: map[string]int{"database": 1, "settings": 1, "switch": 1, "backup_set": 1, "spool": 1, "session_backup": 1}}, b)
	c := o.version(newVersion)
	c.cmdEnv = append(slices.Clone(c.cmdEnv), "NESTBOX_TEST_RELEASE_SITE="+site.URL, "NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo,
		"NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	c.termTime = 2 * patience
	asks := []string{"nestbox " + newVersion + " → " + oldVersion, "The data goes back to the copy of ", "Written since then and lost:"}
	unasked := c.command("install", "--version", oldVersion)
	says(t, "without a terminal", result{stdout: unwrapped(unasked.stdout), code: unasked.code}, 3, asks...)
	if !strings.Contains(unasked.stderr, "needs your yes") || o.journal().ID != j.ID {
		t.Errorf("without a terminal: %s", unasked)
	}
	has(newVersion, lost)
	out, code := c.onTerminal("install", "--version", oldVersion)
	says(t, "going back", result{stdout: unwrapped(stripEscapes(out)), code: code}, 0, append(asks, "Go back to "+oldVersion+"? [y/N]", "nestbox is installed. The entry is online")...)
	back := o.journal()
	o.wantResult(back.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	if back.Kind != switchlog.KindRestore || back.Set != j.Set || back.Caller != switchlog.CallerInstall {
		t.Errorf("the journal: %+v", back)
	}
	has(oldVersion, first, second)
	if r := o.command("inbox", "read", lost); r.code == 0 {
		t.Errorf("a message of after the copy is there: %s", r)
	}
	o.sys.down()
}
