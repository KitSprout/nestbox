package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/app"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/coretest/formone"
	"nestbox/internal/download"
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

// laterClaude is a Claude Code after nextClaude.
const laterClaude = "2.1.370"

// offer has the site name version v, the stand-in too, as its latest.
func offer(t *testing.T, site *fakerelease.ClaudeSite, v string) {
	t.Helper()
	plat, err := download.Platform()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.ReadFile(fakeClaude)
	if err != nil {
		t.Fatal(err)
	}
	site.AddVersion(t, v, plat, exe)
	site.SetChannel("latest", v)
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

// backOnClaude fails unless the keeper of the release before has every service from that
// Claude Code. The process does not tell: the program that a scenario plants as the first
// one starts another file.
func (o *older) backOnClaude(want string) {
	o.t.Helper()
	lay := o.p.layout(o.home)
	b, err := os.ReadFile(lay.KeeperState())
	all, want := filepath.Join(lay.Data, "versions", "claude")+"/", lay.ClaudeExe(want)
	if n := strings.Count(string(b), want); err != nil || n <= len(o.folders) || n != strings.Count(string(b), all) || len(o.running()) != len(o.folders)+1 {
		o.t.Errorf("not every service is of %s (%v)\n%s", want, err, o.logLines("claude.", "service.start"))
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

// oldRelease names a release site that has the release before alone, which reads
// the data of form 1.
func (o *older) oldRelease() []string {
	o.t.Helper()
	b, err := os.ReadFile(o.before)
	if err != nil {
		o.t.Fatal(err)
	}
	site := fakerelease.NewNestbox(o.t)
	site.PublishInfo(releases.Info{Version: oldVersion, MinimumCompatible: oldVersion, ConvertsFrom: oldVersion,
		Reads: map[string]int{"database": 1, "settings": 1, "switch": 1, "backup_set": 1, "spool": 1, "session_backup": 1}}, b)
	return []string{"NESTBOX_TEST_RELEASE_SITE=" + site.URL, "NESTBOX_TEST_RELEASE_REPO=" + fakerelease.NestboxRepo,
		"NESTBOX_TEST_RELEASE_KEY=" + site.KeyBase64()}
}

// The program of the release before, built from its tag, goes to this one by
// its own nestbox update, its services running. First no service comes online on this
// version: everything goes back, and that release runs on the data it had, byte
// for byte. Asked again it switches, and what it had stored is there. An install of
// that release puts the copy back once it is confirmed and brings the host to it again, with
// the Claude Code and the extensions of then; one that needs this version rests there. The
// next update brings all of it forward once more, a folder that is turned off included.
func TestTheReleaseBeforeSwitchesToThisOneAndComesBack(t *testing.T) {
	before := releaseProgram(t) // alone, not beside scenarios whose waits are real time
	scenario(t)
	o := olderOf(t, before, func(o *older) { ofTheRelease(t, o.p.layout(o.home)) }, "web", "docs", "off")
	lay := o.p.layout(o.home)
	ci, notes := addCI(t, o, extdir.Former), addNotes(t, o)
	o.confirmAtTerminal("disable", "off", "--now")
	if !eventually(func() bool { _, on := o.running()["off"]; return !on }) {
		t.Fatalf("the folder turned off still runs\n%s", o.logLines(`"off"`))
	}
	o.folders = []string{"web", "docs"}
	claude := o.claudeSite(activeClaude)
	o.released("")
	send := func(to, tool, body string) string {
		t.Helper()
		id := fmt.Sprintf("s-%d", dropSeq.Add(1))
		hookAs(t, o.session, o.pids["web"], "SessionStart", id)
		out, isErr := toolText(t, ask(t, o.session, o.pids["web"], "send-"+id, call(1, tool, map[string]any{"to": to, body: "look at the logs"}))[1])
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
	first := send("docs", "send", "body")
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
	said := fmt.Sprintf("nestbox %s (the switch to %s failed: start, start_failed)\n", oldVersion, newVersion) // in the words of that release
	if v := o.command("version"); !strings.HasPrefix(v.stdout, said) {
		t.Errorf("version says %q (%s), want %q", v.stdout, r.Detail, said)
	}
	if !eventually(func() bool { return len(o.recordedEvents("nestbox_rolled_back")) == 1 }) {
		t.Errorf("the way back is not told: %s", o.command("events", "--all"))
	}
	o.look()
	second := send("docs", "send", "body")

	if err := os.Remove(o.refuse()); err != nil {
		t.Fatal(err)
	}
	o.updateRun()()
	j = o.journal()
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.startedOnceOn(newVersion)
	has(newVersion, first, second)
	if says := o.updateSays(); !strings.Contains(says, "last update: "+oldVersion+" to "+newVersion+", ") {
		t.Errorf("update says %q", says)
	}
	if n := len(o.openEvents("nestbox_update_waiting")); n != 0 {
		t.Errorf("%d notices are open", n)
	}
	lost := send("docs", "inbox_send", "text")

	// Both extensions are written for an interface that this version does not serve: they
	// rest, what is sent to one waits, and each goes on once a version for the next is there.
	for name, fix := range map[string]string{"ci": "once it is written for interface 2, run 'nestbox extensions update ci'", "notes": "run 'nestbox extensions update notes'"} {
		if state, why := o.extension(name); state != "problem" || why != "interface 1 is not served by this version; "+fix {
			t.Errorf("%s is %q: %q", name, state, why)
		}
	}
	if r := o.command("notes", "add"); r.code == 0 || !strings.Contains(r.stderr, "interface 1 is not served by this version") {
		t.Errorf("a command of one that rests: %s", r)
	}
	if out, code := o.onTerminal("extensions", "update", "notes"); code == 0 || !strings.Contains(unwrapped(stripEscapes(out)), "its repository has no version yet that is written for interface 2") {
		t.Errorf("the update to a version that is still written for interface 1: exit %d\n%s", code, out)
	}
	rested := send("extension:ci", "inbox_send", "text")
	if out, code := o.onTerminal("extensions", "update", "ci"); code == 0 || !strings.Contains(unwrapped(stripEscapes(out)), "have to be written for interface 2 first") {
		t.Errorf("the update of files that are still written for interface 1: exit %d\n%s", code, out)
	}
	ci.writtenFor(t, extdir.Former, extdir.Interface)
	if out, code := o.onTerminal("extensions", "update", "ci"); code != 0 {
		t.Fatalf("the update of ci: exit %d\n%s", code, out)
	}
	if !within(commandTime, func() bool { return o.inboxState(rested) == "read" }) {
		t.Errorf("the message that waited for ci is %s\n%s", o.inboxState(rested), o.logLines("inbox.handover"))
	}

	// Claude Code and one extension are updated twice, and the other one now needs this version.
	// No service has a session, which each update waits for: a shorter wait, for this part alone.
	limits := slices.Clone(o.extraEnv)
	o.sys.down()
	o.hurry()
	o.sys.up()
	o.onlineOn(newVersion)
	for i, v := range []string{nextClaude, laterClaude} {
		offer(t, claude, v)
		if out, code := o.onTerminal("update"); code != 0 {
			t.Fatalf("the update to Claude Code %s: exit %d\n%s", v, code, out)
		}
		o.onlineOn(newVersion)
		o.onClaude(v)
		notes.publish(t, extdir.Interface, fmt.Sprintf("1.%d.0", i+1))
		if out, code := o.onTerminal("extensions", "update", "notes"); code != 0 {
			t.Fatalf("the update of the extension: exit %d\n%s", code, out)
		}
		notes.runs(t, o, fmt.Sprintf("1.%d.0", i+1))
	}
	// The sweep at the start deletes the versions that nothing needs, which those of the copy
	// are not: at once, or after the check of the files that it met.
	unneeded := filepath.Dir(lay.ClaudeExe("2.1.340"))
	if err := os.CopyFS(unneeded, os.DirFS(filepath.Dir(lay.ClaudeExe(nextClaude)))); err != nil {
		t.Fatal(err)
	}
	o.sys.down()
	o.extraEnv = limits
	o.sys.up()
	o.onlineOn(newVersion)
	if !eventually(func() bool { _, err := os.Stat(unneeded); return errors.Is(err, os.ErrNotExist) }) {
		t.Fatalf("a Claude Code that nothing needs is still there\n%s", o.logLines("versions.sweep"))
	}
	if _, err := os.Stat(lay.ClaudeExe(activeClaude)); err != nil {
		t.Errorf("the Claude Code of the copy: %v", err)
	}
	written, rests := notes.data(t, o), "interface 2 is not known to this version of nestbox; a newer one may know it" // in the words of that release

	c := o.version(newVersion)
	c.cmdEnv = append(append(slices.Clone(c.cmdEnv), o.extraEnv...), o.oldRelease()...) // the site of Claude Code too
	c.termTime = 2 * patience
	asks := []string{"nestbox " + newVersion + " → " + oldVersion, "The data goes back to the copy of ", "Written since then and lost:",
		"Claude Code goes back to " + activeClaude + ", notes to 1.0.0; the extensions' own data stays as it is.",
		"After that Claude Code may be updated again by itself, as update.claude says.",
		"Extensions that do not run on " + oldVersion, "ci 1.0.0: " + rests}
	// A minute after the switch the record of an update of Claude Code may have taken its place.
	stood := o.journal().ID
	unasked := c.command("install", "--version", oldVersion)
	says(t, "without a terminal", result{stdout: unwrapped(unasked.stdout), code: unasked.code}, 3, asks...)
	if !strings.Contains(unasked.stderr, "needs your yes") || o.journal().ID != stood {
		t.Errorf("without a terminal: %s", unasked)
	}
	var form struct {
		Outcome    string
		Extensions []struct{ Name, Version, Reason string }
	}
	unasked = c.command("install", "--version", oldVersion, "--json")
	if err := json.Unmarshal([]byte(unasked.stdout), &form); err != nil || unasked.code != 3 || form.Outcome != "needs_confirmation" ||
		len(form.Extensions) != 1 || form.Extensions[0].Name != "ci" || form.Extensions[0].Reason != rests {
		t.Errorf("as JSON (%v): %+v, %s", err, form, unasked)
	}
	has(newVersion, lost)
	out, code := c.onTerminal("install", "--version", oldVersion)
	says(t, "going back", result{stdout: unwrapped(stripEscapes(out)), code: code}, 0, append(asks, "Go back to "+oldVersion+"? [y/N]", "nestbox is installed. Its own folder, the entry, is online")...)
	back := o.journal()
	o.wantResult(back.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	if back.Kind != switchlog.KindRestore || back.Set != j.Set || back.Caller != switchlog.CallerInstall {
		t.Errorf("the journal: %+v", back)
	}
	has(oldVersion, first, second)
	if r := o.command("inbox", "read", lost); r.code == 0 {
		t.Errorf("a message of after the copy is there: %s", r)
	}
	o.backOnClaude(activeClaude)
	if n := claude.Hits("/" + activeClaude + "/manifest.json"); n != 0 {
		t.Errorf("Claude Code %s was asked for %d times", activeClaude, n)
	}
	if now := notes.data(t, o); now != written {
		t.Errorf("the extension's data was %q and is %q", written, now)
	}
	notes.runs(t, o, "1.0.0")
	if state, why := o.extension("ci"); state != "problem" || why != rests {
		t.Errorf("the extension that %s cannot run is %q: %q", oldVersion, state, why)
	}
	o.look()
	item := send("extension:ci", "send", "body")
	if s := o.inboxState(item); s != "unread" {
		t.Errorf("the message to that extension is %q", s)
	}

	// Forward again it goes on by itself, and once it is time for the next try gets what waited.
	o.steerSwitch("convert/recording hold")
	o.updateRun()()
	o.waitHeld()
	o.change(`UPDATE inbox_progress SET next_at = 1`)
	o.steerSwitch("")
	o.wantResult(o.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	has(newVersion, first, second)
	if state, why := o.extension("ci"); state != "ok" {
		t.Errorf("the extension that rested is %q: %q", state, why)
	}
	if !within(commandTime, func() bool { return o.inboxState(item) == "read" }) {
		t.Errorf("the message to the extension is %s\n%s", o.inboxState(item), o.logLines("inbox.handover"))
	}
	o.sys.down()
}

// notesExt is an extension of a repository, whose command notes in its data folder which
// version of it ran.
type notesExt struct{ repo string }

func addNotes(t *testing.T, o *older) notesExt {
	t.Helper()
	n := notesExt{repo: filepath.Join(o.home, "notes-repo")}
	n.publish(t, extdir.Former, "1.0.0")
	if out, code := o.onTerminal("extensions", "add", "file://"+n.repo); code != 0 || !strings.Contains(out, "notes was added") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	n.runs(t, o, "1.0.0")
	return n
}

// publish commits version v, written for the interface, and its tag to the repository, which it makes at first.
func (n notesExt) publish(t *testing.T, number, v string) {
	t.Helper()
	if err := os.MkdirAll(n.repo, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"nestbox-extension.json": `{` + number + `, "name": "notes", "version": "` + v + `", "brief": "note the version",
			"commands": [{"name": "add", "kind": "query", "brief": "note the version", "run": ["./add.sh"]}]}`,
		"add.sh": "#!/bin/sh\nbasename \"$NESTBOX_EXT_DIR\" | tee -a \"$NESTBOX_EXT_DATA/notes\"\n",
	} {
		if err := os.WriteFile(filepath.Join(n.repo, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("/bin/sh", "-c", `git init -q && git add . && git commit -q -m "$0" && git tag "$0"`, "v"+v)
	cmd.Dir = n.repo
	cmd.Env = append([]string{"HOME=" + n.repo, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}, extdir.GitAtRest...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git: %v\n%s", err, out)
	}
}

// runs runs its command, which version v has to answer.
func (n notesExt) runs(t *testing.T, o *older, v string) {
	t.Helper()
	if r := o.command("notes", "add"); r.code != 0 || r.stdout != v+"\n" {
		t.Errorf("version %s of the extension does not run: %s", v, r)
	}
}

// extension is the state of an installed extension and the reason for it.
func (o *older) extension(name string) (state, why string) {
	o.t.Helper()
	type row struct{ Name, State, Reason string }
	var l struct{ Rows, Extensions []row } // the second as the release before names them
	r := o.command("extensions", "--json")
	if err := json.Unmarshal([]byte(r.stdout), &l); err != nil {
		o.t.Fatalf("extensions --json: %v\n%s", err, r)
	}
	for _, x := range append(l.Rows, l.Extensions...) {
		if x.Name == name {
			return x.State, x.Reason
		}
	}
	return "", ""
}

func (n notesExt) data(t *testing.T, o *older) string {
	t.Helper()
	b, err := os.ReadFile(o.data("extensions", "notes", "data", "notes"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
