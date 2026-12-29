package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// inOrder says where the calls stop following the order given, "" when they
// follow it.
func inOrder(calls, order []string) string {
	i := 0
	for _, c := range calls {
		if i < len(order) && strings.HasPrefix(c, order[i]) {
			i++
		}
	}
	if i == len(order) {
		return ""
	}
	return order[i]
}

// A whole run adds the expiring folder after the work folder, backs up and
// restores before disable, waits for the expiry after usage and records the
// Remote Control sessions before remove; the capture and the standard output
// list the sessions and environments to archive.
func TestTheBackupTheExpiryAndTheSessionsRecordInAWholeRun(t *testing.T) {
	w, l := newWorld(t)
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	order := []string{"nestbox add " + l.p.Work, "nestbox add " + l.p.Expire + " --expires 3m --expire-action remove",
		"nestbox folders --json", "nestbox folders", "nestbox status -v",
		"nestbox settings set backup.destination " + l.p.Backup, "nestbox backup --json --verbose", "nestbox backup run", "nestbox backup --json --verbose",
		"nestbox backup restore --folder work --to " + l.p.Restored, "nestbox changes --all --json",
		"nestbox disable work", "nestbox usage", "nestbox events --all --json", "nestbox install",
		"nestbox sessions --all --limit 0 --json", "nestbox remove work", "nestbox uninstall --purge"}
	if at := inOrder(w.calls, order); at != "" {
		t.Fatalf("out of order at %q:\n%s", at, strings.Join(w.calls, "\n"))
	}
	cap, tell := captureOf(l), fmt.Sprint(l.tell)
	for _, want := range []string{"expiring expires at ", "expiring was gone ", "the backup run nb-live/20270115T080000Z: 1 files",
		"the restore wrote " + filepath.Join(l.p.Restored, "external"),
		"session session_entry0 (nestbox: cse_entry0), folder entry, address nb-live/entry/1, active; from the session list, the logs, the bridge pointer",
		"session session_expiring0 (nestbox: cse_expiring0), folder expiring",
		"environment env_entry1, Remote Control environment nb-live/entry",
		"environment env_expiring1, Remote Control environment nb-live/expiring",
		"environment env_work1, Remote Control environment nb-live/work"} {
		if !strings.Contains(cap, want) {
			t.Errorf("the capture lacks %q", want)
		}
	}
	if !strings.Contains(tell, "to archive in the Claude app:\n  session session_entry0") ||
		!strings.Contains(tell, "  environment env_work1, Remote Control environment nb-live/work") {
		t.Errorf("the standard output does not list the sessions:\n%s", tell)
	}
}

// An expiry that is not carried out fails after the expiry, the warden's
// check and the online wait, saying what was seen.
func TestAnExpiryNotCarriedOutFails(t *testing.T) {
	w, l := newWorld(t)
	w.noExpiry = true
	if code := l.Run(context.Background()); code != 1 {
		t.Fatalf("exit %d", code)
	}
	failed := strings.Join(l.failed, "\n")
	if !strings.Contains(failed, "the expiry of expiring passes: expiring was still listed (online) 2m0s after its expiry") {
		t.Fatalf("failures: %s", failed)
	}
	if !w.called("nestbox install") || !w.called("nestbox remove work") {
		t.Errorf("the steps ended after the expiry's check")
	}
}

// The expiry the list gives must be a removal at the time the add asked
// for.
func TestExpiryProblems(t *testing.T) {
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	r := Result{Started: start, Took: 20 * time.Second}
	row := func(at time.Time, action string) folderRow {
		f := folderRow{Short: expireName}
		f.Expires = &struct {
			At     time.Time `json:"at"`
			Action string    `json:"action"`
		}{at, action}
		return f
	}
	if p := expiryProblems(row(start.Add(3*time.Minute+10*time.Second), "remove"), r, 3*time.Minute); p != nil {
		t.Errorf("within the add: %v", p)
	}
	if p := expiryProblems(row(start.Add(time.Hour), "disable"), r, 3*time.Minute); len(p) != 2 {
		t.Errorf("another time and action: %v", p)
	}
	if p := expiryProblems(folderRow{Short: expireName}, r, 3*time.Minute); len(p) != 1 || !strings.Contains(p[0], "no expiry") {
		t.Errorf("none: %v", p)
	}
	plain := "FOLDER    PATH  STATE    EXPIRES           ON EXPIRY  DELIVER\nexpiring  /tmp/x  enabled  2026-12-18 09:03  remove\n"
	if p := rowWith(plain, expireName, "remove", "folders"); p != nil {
		t.Errorf("the row: %v", p)
	}
	if p := rowWith(plain, "work", "remove", "folders"); len(p) != 1 || !strings.Contains(p[0], "does not list work") {
		t.Errorf("absent: %v", p)
	}
}

// A backup whose manifest lacks the probe fails, and so does a restore that
// writes nothing; the steps go on.
func TestABackupWithoutTheProbeFails(t *testing.T) {
	w, l := newWorld(t)
	w.extra = func(line string) (Result, bool) {
		if line == "backup run" {
			_ = os.Remove(l.p.Probe)
		}
		return Result{}, false
	}
	if code := l.Run(context.Background()); code != 1 {
		t.Fatalf("exit %d", code)
	}
	failed := strings.Join(l.failed, "\n")
	for _, want := range []string{"back up now: the last backup holds 0 files in \"nb-live/20270115T080000Z\"",
		"restore work elsewhere: the backup gave no name of the probe"} {
		if !strings.Contains(failed, want) {
			t.Errorf("no failure saying %q:\n%s", want, failed)
		}
	}
	if !w.called("nestbox disable work") {
		t.Errorf("the steps ended after the backup's check")
	}
}

// The manifest's checks: the host, the probe's SHA-256 and copy, and no
// login data or data location in it.
func TestManifestProblems(t *testing.T) {
	_, l := newWorld(t)
	must(t, os.MkdirAll(l.p.Memory, 0o700))
	defer os.RemoveAll(l.p.Root)
	must(t, os.WriteFile(l.p.Probe, []byte(probeText(l.p.Root)), 0o600))
	run := "nb-live/20261218T090000Z"
	rel := "external/" + strings.TrimPrefix(realPath(l.p.Probe), "/")
	copyPath := filepath.Join(l.p.Backup, run, rel)
	must(t, os.MkdirAll(filepath.Dir(copyPath), 0o700))
	must(t, os.WriteFile(copyPath, []byte(probeText(l.p.Root)), 0o600))
	var m manifestDoc
	m.Host = "nb-live"
	m.Files = append(m.Files, struct {
		Rel    string `json:"rel"`
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
		Run    string `json:"run"`
	}{Rel: rel, Path: realPath(l.p.Probe), SHA256: "00", Run: run})
	p := l.manifestProblems(m)
	if len(p) != 1 || !strings.Contains(p[0], "the manifest gives the probe the SHA-256 00") {
		t.Errorf("a wrong SHA-256: %v", p)
	}
	if l.probeRel != rel {
		t.Errorf("the probe's name %q", l.probeRel)
	}
	m.Host = "other"
	m.Files[0].Path = filepath.Join(l.cfg.Home, ".claude", ".credentials.json")
	p = l.manifestProblems(m)
	if len(p) != 3 {
		t.Errorf("another host, login data, no probe: %v", p)
	}
}

// With --turns the mail folder is added and given its delivery list before turn 1,
// turn 5 sends to it from the work folder's session, turn 6 finds the
// message delivered to a session of it, and it is removed before the backup.
func TestTheMailFolderAndItsTurns(t *testing.T) {
	w, l, _ := newTurnWorld(t)
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	order := []string{"nestbox add " + l.p.Mail, "nestbox settings set folder.deliver [{way = 'next_turn'}] --folder mail",
		"nestbox folders --json", "nestbox sessions --folder entry --verbose --json", "nestbox sessions --folder work --verbose --json",
		"nestbox inbox --folder mail --all --verbose --json", "nestbox sessions --folder mail --verbose --json", "nestbox inbox --all --verbose --json",
		"nestbox remove mail --now", "nestbox settings set backup.destination", "nestbox disable work"}
	if at := inOrder(w.calls, order); at != "" {
		t.Fatalf("out of order at %q:\n%s", at, strings.Join(w.calls, "\n"))
	}
	cap := captureOf(l)
	for _, want := range []string{"prompt: " + turnPrompts[4], "prompt: " + turnPrompts[5], "the session's transcript: " +
		filepath.Join(l.p.ProjectsDir, projectDirName(realPath(l.p.Mail)))} {
		if !strings.Contains(cap, want) {
			t.Errorf("the capture lacks %q", want)
		}
	}
	if strings.Contains(turnPrompts[5], mailText) {
		t.Errorf("turn 6's prompt names the message, so it would not show the delivery")
	}
}

// A message not delivered at turn 6's start fails with the session's last
// reply.
func TestAMessageNotDeliveredFails(t *testing.T) {
	_, l, f := newTurnWorld(t)
	f.noDelivery = true
	if code := l.Run(context.Background()); code != 1 {
		t.Fatalf("exit %d", code)
	}
	failed := strings.Join(l.failed, "\n")
	for _, want := range []string{"turn 6: the session mail/1 gets the message at its turn's start: the message msg-01JF61MAIL is unread, not read",
		"has no delivered step by nb-live/mail/1 after the message was written", "the session's transcript was not found"} {
		if !strings.Contains(failed, want) {
			t.Errorf("no failure saying %q:\n%s", want, failed)
		}
	}
}

// The delivery's checks on sample records.
func TestDeliveredTo(t *testing.T) {
	pause := time.Date(2026, 12, 18, 9, 10, 0, 0, time.UTC)
	all := `{"schema":3,"rows":[{"id":"msg-03","kind":"message","state":"read","from":"nb-live/work/1","to":"nb-live/mail",` +
		`"text":"live-check-mail","session":"nb-live/mail/1","history":[{"at":"2026-12-18T09:09:00Z","action":"written","by":"nb-live/work/1"},` +
		`{"at":"2026-12-18T09:10:02Z","action":"delivered","by":"nb-live/mail/1"},{"at":"2026-12-18T09:10:03Z","action":"state","by":"nb-live/mail/1","state":"read"}]}]}`
	d, err := parseInbox(all)
	if err != nil {
		t.Fatal(err)
	}
	if p := deliveredTo(d, "msg-03", "nb-live/mail/1", pause); p != nil {
		t.Errorf("delivered: %v", p)
	}
	if p := deliveredTo(d, "", "nb-live/mail/1", pause); p != nil {
		t.Errorf("found by its text: %v", p)
	}
	if p := deliveredTo(d, "msg-03", "nb-live/mail/1", pause.Add(time.Minute)); len(p) != 1 {
		t.Errorf("delivered before the pause: %v", p)
	}
	if p := deliveredTo(d, "msg-03", "nb-live/mail/2", pause); len(p) != 2 {
		t.Errorf("another session: %v", p)
	}
	if p := deliveredTo(d, "msg-04", "nb-live/mail/1", pause); len(p) != 1 || !strings.Contains(p[0], "does not list") {
		t.Errorf("absent: %v", p)
	}
}

// The record of sessions: both id forms of one session merge, the
// environments come from the service's log only, and a session's own log
// names it.
func TestTheRemoteControlRecord(t *testing.T) {
	if suffixOf("cse_01AbC") != "01AbC" || suffixOf("session_01AbC") != "01AbC" || suffixOf("pid:42") != "" || suffixOf("cse_") != "" {
		t.Errorf("the id forms")
	}
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "debug.log"), []byte(
		"2026-12-18T09:00:00.000Z [DEBUG] [bridge:init] Registered, server environmentId=env_01X\n"+
			"2026-12-18T09:05:00.000Z [DEBUG] [bridge:init] Registered, server environmentId=env_01Y\n"+
			"2026-12-18T09:06:00.000Z [DEBUG] something else\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "debug-cse_01AbC.log"), []byte("[bridge:init] Registered, server environmentId=env_echo\n"), 0o600))
	pointer := filepath.Join(dir, "bridge-pointer.json")
	must(t, os.WriteFile(pointer, []byte(`{"environmentId":"env_01Y","sessionId":"session_01AbC"}`), 0o600))
	var r rcRecord
	r.addLogs("work", dir)
	r.addPointer("work", pointer)
	r.addList(sessionsDoc{Sessions: []sessionRow{{ID: "cse_01AbC", Address: ptr("nb-live/work/1"), Title: ptr("Hello"),
		Folder: "work", State: "archived"}, {ID: "pid:7", Folder: "work"}}})
	got := strings.Join(r.lines("nb-live"), "\n")
	want := `session session_01AbC (nestbox: cse_01AbC), folder work, address nb-live/work/1, titled "Hello", archived; from the logs, the bridge pointer, the session list
environment env_01X, Remote Control environment nb-live/work
environment env_01Y, Remote Control environment nb-live/work`
	if got != want {
		t.Errorf("lines:\n%s\nwant:\n%s", got, want)
	}
	var none rcRecord
	if strings.Join(none.lines("nb-live"), "") != "none found" {
		t.Errorf("an empty record")
	}
}

// The run's own folders and files are made inside the run folder before
// install, the probe among them, and the plan names them.
func TestTheRunsFilesAreInsideTheRunFolder(t *testing.T) {
	w, l := newWorld(t)
	var b strings.Builder
	l.plan(&b)
	if len(w.calls) != 0 {
		t.Fatalf("the plan ran %v", w.calls)
	}
	for _, want := range []string{l.p.Probe, l.p.Backup, l.p.Restored, l.p.Expire, l.workSettings(),
		"the expiry of expiring passes", "record the Remote Control sessions", realPath(l.p.Expire)} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the plan lacks %q", want)
		}
	}
	for _, d := range append(l.madeDirs(), l.p.Probe, l.workSettings(), l.p.Restored) {
		if !within(d, l.p.Root) {
			t.Errorf("%s is outside the run folder", d)
		}
	}
	for _, k := range []string{realPath(l.p.Expire), realPath(l.p.Mail)} {
		if !contains(l.runKeys(), k) {
			t.Errorf("the run's keys lack %s", k)
		}
	}
}

// --expire-in outside 1m to 30m is a usage error.
func TestTheExpireInFlag(t *testing.T) {
	var out, errb strings.Builder
	for _, v := range []string{"30s", "31m"} {
		if code := mainWith([]string{"--nestbox", "/x/nestbox", "--expire-in", v, "--dry-run"}, &out, &errb); code != 2 {
			t.Errorf("--expire-in %s: exit %d", v, code)
		}
	}
	if code := mainWith([]string{"--nestbox", "/x/nestbox", "--root", "/tmp/nblive-dry", "--expire-in", "2m", "--dry-run"}, &out, &errb); code != 0 ||
		!strings.Contains(out.String(), "--expires 2m --expire-action remove") {
		t.Errorf("--expire-in 2m: exit %d\n%s", code, out.String())
	}
}

// The clean-up removes, after uninstall, the transcript copies in Claude
// Code's child-logs folder named by the sessions the run recorded, and
// nothing else there; a stranger's copy that grew during the run is no
// failure, one that is gone is.
func TestTheRunsSessionCopiesAreRemovedAndNoOtherFile(t *testing.T) {
	for _, gone := range []bool{false, true} {
		w, l := newWorld(t)
		dir := l.p.ChildLogs
		must(t, os.MkdirAll(dir, 0o700))
		owner := filepath.Join(dir, copyPrefix+"cse_owner1"+copySuffix)
		other := filepath.Join(dir, copyPrefix+"cse_owner2"+copySuffix)
		must(t, os.WriteFile(owner, []byte("{}\n"), 0o600))
		must(t, os.WriteFile(other, []byte("{}\n"), 0o600))
		run := filepath.Join(dir, copyPrefix+"cse_work0"+copySuffix)
		w.extra = func(line string) (Result, bool) {
			switch {
			case strings.HasPrefix(line, "add "+l.p.Work):
				must(t, os.WriteFile(run, []byte("{}\n"), 0o600))
				must(t, os.WriteFile(owner, []byte("{}\n{}\n"), 0o600))
			case line == "backup run" && gone:
				must(t, os.Remove(other))
			}
			return Result{}, false
		}
		code := l.Run(context.Background())
		cap := captureOf(l)
		if _, err := os.Lstat(run); err == nil {
			t.Errorf("gone %v: the run's copy is still there", gone)
		}
		if _, err := os.Lstat(owner); err != nil {
			t.Errorf("gone %v: the owner's copy was removed", gone)
		}
		if !strings.Contains(cap, "removed "+run) ||
			!strings.Contains(cap, "~/.claude/child-logs: 1 entries that are not the run's grew or were written") {
			t.Errorf("gone %v: the capture does not say what was removed and what grew:\n%s", gone, cap)
		}
		failed := strings.Join(l.failed, "\n")
		switch {
		case !gone && code != 0:
			t.Errorf("exit %d: %s", code, failed)
		case gone && !strings.Contains(failed, "the owner's state: ~/.claude/child-logs: an entry that is not the run's is gone: "+
			filepath.Base(other)):
			t.Errorf("a stranger's copy gone: %s", failed)
		}
	}
}

// The comparison of the child-logs folder on its own: a copy of the run's
// left, an entry shrunk or of another kind are failures; new and grown
// entries are not.
func TestChildLogsProblems(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	before := OwnerState{ChildLogs: map[string]childEntry{"a": {Size: 10, Mod: at}, "b": {Size: 10, Mod: at}, "c": {Size: -1, Mod: at}}}
	after := OwnerState{ChildLogs: map[string]childEntry{"a": {Size: 20, Mod: at.Add(time.Second)}, "b": {Size: 5, Mod: at},
		"c": {Size: 3, Mod: at}, "new": {Size: 1}, "run": {Size: 1}}}
	got := strings.Join(childLogsProblems(before, after, []string{"run"}), "\n")
	for _, want := range []string{"the run's session copy is still there: run", "shrank from 10 to 5 bytes: b", "changed its kind: c"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.HasSuffix(got, " a") || strings.Contains(got, " a\n") || strings.Contains(got, "new") {
		t.Errorf("a grown or new entry is a failure:\n%s", got)
	}
	if n := childLogsNotes(before, after, []string{"run"}); !strings.Contains(n, "2 entries that are not the run's grew or were written and 1 are new") {
		t.Errorf("notes: %s", n)
	}
}
