package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock moves only when the run waits.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
	return ctx.Err()
}

// world plays the nestbox program, Claude Code's purge and launchd for one
// run, on the test's temporary home and run folder.
type world struct {
	t      *testing.T
	l      *live
	mu     sync.Mutex
	calls  []string // every command and launchctl action, in order
	loaded map[string]bool
	states map[string]string
	// failAt makes the nestbox command whose arguments start with it fail.
	failAt string
	// neverOnline keeps a folder from coming online.
	neverOnline string
	// ownerPID is the pid launchctl print shows for the owner's service.
	ownerPID string
	// openEvent is an event the status shows open.
	openEvent string
	// bootoutLinger keeps a booted-out service loaded for this many more
	// prints after each bootout, as launchd does while the keeper stops its
	// services; linger counts them down.
	bootoutLinger, linger int
	// late leaves a service process of the instance running after
	// uninstall, which writes into the data location again.
	late        bool
	uninstalled bool
	// entryKept: the entry folder was there before install, so uninstall
	// --purge takes only its own file from it, as the program does.
	entryKept bool
	// extra answers a command first when it gives ok (the turn steps' fake).
	extra func(line string) (Result, bool)
	// listed are the folders on the list but the entry, by short name;
	// added every folder ever added, in order.
	listed map[string]*fakeFolder
	added  []string
	// events are the recorded events; changes the changes the world made.
	events  []map[string]any
	changes []changeRow
	// dest is the backup destination; lastRun the last backup's run folder.
	dest, lastRun string
	runFiles      int
	// noExpiry keeps a passed expiry from being carried out.
	noExpiry bool
	ext      extFake
	answers  answersFake
	// up plays the update of a run with --from.
	up updateFake
}

// fakeFolder is one listed folder of the world.
type fakeFolder struct {
	path      string
	expiresAt time.Time
	action    string
	items     []any // the delivery list
}

// Under lists the processes running from the run folder: none, unless a
// late one is left after uninstall.
func (w *world) Under(_ context.Context, roots []string) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ps := w.up.processes(w, roots); ps != nil {
		return ps, nil
	}
	if !w.late || !w.uninstalled {
		return nil, nil
	}
	_ = os.MkdirAll(filepath.Join(w.l.p.Data, "logs", "services", "entry", entryName), 0o700)
	return []string{"84113 " + filepath.Join(w.l.p.Data, "versions", "claude", "2.1.345", "claude") + " remote-control"}, nil
}

func (w *world) note(s string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, s)
}

func (w *world) called(prefix string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (w *world) Print(_ context.Context, target string) (string, bool, error) {
	label := target[strings.LastIndexByte(target, '/')+1:]
	if label == defaultKeeperLabel {
		if w.ownerPID == "" {
			return "", false, nil
		}
		return "gui/501/nestbox.keeper = {\n\tstate = running\n\tpid = " + w.ownerPID + "\n}\n", true, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.loaded[label] && w.linger > 0 {
		w.linger--
		return "", true, nil
	}
	return "", w.loaded[label], nil
}

func (w *world) Bootout(_ context.Context, target string) error {
	label := target[strings.LastIndexByte(target, '/')+1:]
	w.note("launchctl bootout " + target)
	if err := checkOwnTarget(label); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.loaded[label] = false
	w.linger = w.bootoutLinger
	for k := range w.states {
		delete(w.states, k)
	}
	return nil
}

func (w *world) Bootstrap(_ context.Context, domain, plist string) error {
	w.note("launchctl bootstrap " + domain + " " + plist)
	label := strings.TrimSuffix(filepath.Base(plist), ".plist")
	if err := checkOwnTarget(label); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.loaded[label] = true
	w.states[entryName] = "online"
	for short := range w.listed {
		w.states[short] = "online"
	}
	w.up.booted(w)
	return nil
}

// serviceLogs writes a folder's service log and one session's log, as a
// service does at its start.
func (w *world) serviceLogs(short string) {
	kind := "folder"
	if short == entryName {
		kind = "entry"
	}
	dir := filepath.Join(w.l.p.Data, "logs", "services", kind, short)
	must(w.t, os.MkdirAll(dir, 0o700))
	line := "2027-01-15T08:00:00.000Z [DEBUG] " + registeredLine + "env_" + short + "1\n"
	must(w.t, os.WriteFile(filepath.Join(dir, "debug.log"), []byte(line), 0o600))
	must(w.t, os.WriteFile(filepath.Join(dir, "debug-cse_"+short+"0.log"), nil, 0o600))
}

// tickExpiry carries out a passed expiry: the folder leaves the list and a
// record is kept.
func (w *world) tickExpiry() {
	if w.noExpiry {
		return
	}
	now := w.l.clk.Now()
	for short, f := range w.listed {
		if f.expiresAt.IsZero() || now.Before(f.expiresAt.Add(time.Minute)) {
			continue
		}
		delete(w.listed, short)
		delete(w.states, short)
		w.events = append(w.events, map[string]any{"id": "evt-9", "code": "folder_expired", "kind": "record", "folder": short,
			"state": "record", "what": "Expired and removed; nothing on disk was deleted."})
	}
}

// listJSON is folders --json.
func (w *world) listJSON() string {
	rows := []any{map[string]any{"folder": entryName, "path": w.l.p.Entry, "enabled": true, "expires": nil, "deliver": []any{}}}
	for _, short := range w.added {
		f, ok := w.listed[short]
		if !ok {
			continue
		}
		var exp any
		if !f.expiresAt.IsZero() {
			exp = map[string]any{"at": f.expiresAt, "action": f.action}
		}
		list := append([]any{}, f.items...)
		rows = append(rows, map[string]any{"folder": short, "path": f.path, "enabled": true, "expires": exp, "deliver": list})
	}
	b, _ := json.Marshal(map[string]any{"schema": 3, "host": w.l.cfg.HostName, "rows": rows})
	return string(b)
}

// backupRun copies the memory folder the work folder's settings name, as
// the program's backup does, and writes the manifest.
func (w *world) backupRun() string {
	p := w.l.p
	b, _ := os.ReadFile(filepath.Join(p.Work, ".claude", "settings.json"))
	var set struct {
		Dir string `json:"autoMemoryDirectory"`
	}
	_ = json.Unmarshal(b, &set)
	run := w.l.cfg.HostName + "/20270115T080000Z"
	must(w.t, os.MkdirAll(filepath.Join(w.dest, run), 0o700))
	files := []map[string]any{}
	_ = filepath.WalkDir(set.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		data, _ := os.ReadFile(path)
		rel := "external/" + strings.TrimPrefix(path, "/")
		dst := filepath.Join(w.dest, run, rel)
		must(w.t, os.MkdirAll(filepath.Dir(dst), 0o700))
		must(w.t, os.WriteFile(dst, data, 0o600))
		sum := sha256.Sum256(data)
		files = append(files, map[string]any{"rel": rel, "path": path, "sha256": hex.EncodeToString(sum[:]), "size": len(data), "run": run})
		return nil
	})
	m, _ := json.Marshal(map[string]any{"schema": 1, "host": w.l.cfg.HostName, "dir": run, "files": files})
	must(w.t, os.WriteFile(filepath.Join(w.dest, run, "manifest.json"), m, 0o600))
	w.lastRun, w.runFiles = run, len(files)
	return fmt.Sprintf("Backup 20270115T080000Z is in %s: %d files, %d copied.\n", filepath.Join(w.dest, w.l.cfg.HostName), len(files), len(files))
}

// restore writes the last run's files under the path given.
func (w *world) restore(to string) {
	var m manifestDoc
	b, _ := os.ReadFile(filepath.Join(w.dest, w.lastRun, "manifest.json"))
	_ = json.Unmarshal(b, &m)
	for _, f := range m.Files {
		data, _ := os.ReadFile(filepath.Join(w.dest, f.Run, f.Rel))
		dst := filepath.Join(to, f.Rel)
		must(w.t, os.MkdirAll(filepath.Dir(dst), 0o700))
		must(w.t, os.WriteFile(dst, data, 0o600))
	}
	w.changes = append(w.changes, changeRow{ID: "r7q2", Kind: "backup_restore", State: "applied", ConfirmedBy: "terminal"})
}

// trust sets or removes a folder's key in the global file, as the program
// and Claude Code do.
func (w *world) trust(dir string, on bool) {
	path := w.l.p.ClaudeJSON
	b, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		w.t.Fatal(err)
	}
	projects, _ := doc["projects"].(map[string]any)
	key := realPath(dir)
	if on {
		projects[key] = map[string]any{"hasTrustDialogAccepted": true, "allowedTools": []any{}}
	} else if p, ok := projects[key].(map[string]any); ok {
		delete(p, "hasTrustDialogAccepted")
	}
	out, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) Run(_ context.Context, c Cmd) Result {
	if w.l.cfg.From != "" {
		return w.up.run(w, c)
	}
	return w.play(c)
}

// play answers a command as the build under test does.
func (w *world) play(c Cmd) Result {
	r := Result{Started: time.Unix(1_800_000_000, 0)}
	line := strings.Join(c.Args[1:], " ")
	if filepath.Base(c.Args[0]) == "claude" {
		w.note("claude " + line)
		return r
	}
	w.note("nestbox " + line)
	if !strings.Contains(strings.Join(c.Env, "\n"), dataHomeVar+"="+w.l.p.DataHome) {
		w.t.Errorf("%s ran without %s", line, dataHomeVar)
	}
	for _, kv := range c.Env {
		if strings.HasPrefix(kv, "CLAUDECODE=") || strings.HasPrefix(kv, "NESTBOX_ROLE=") {
			w.t.Errorf("%s ran with %s", line, kv)
		}
	}
	if !c.Detached {
		w.t.Errorf("%s was not started detached", line)
	}
	if w.failAt != "" && strings.HasPrefix(line, w.failAt) {
		r.Code, r.Stderr = 1, "error: the step failed on purpose\n"
		return r
	}
	p := w.l.p
	if w.extra != nil {
		if er, ok := w.extra(line); ok {
			er.Started = r.Started
			return er
		}
	}
	if !strings.HasPrefix(line, "install") && !strings.HasPrefix(line, "uninstall") && c.Args[0] != p.Bin {
		w.t.Errorf("%s ran %s, not the installed copy", line, c.Args[0])
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if er, ok := w.extension(line, c); ok {
		er.Started = r.Started
		return er
	}
	if er, ok := w.answer(line, c); ok {
		er.Started = r.Started
		return er
	}
	switch {
	case strings.HasPrefix(line, "install"):
		_, err := os.Stat(p.Bin)
		if want := map[bool]string{false: w.l.exe(true), true: p.Bin}[err == nil]; c.Args[0] != want {
			w.t.Errorf("install ran %s, not %s", c.Args[0], want)
		}
		again := err == nil
		if _, err := os.Stat(p.Entry); err == nil && !again {
			w.entryKept = true
		}
		must(w.t, os.MkdirAll(filepath.Dir(p.Bin), 0o700))
		must(w.t, os.WriteFile(p.Bin, []byte("#!/bin/sh\n"), 0o700))
		must(w.t, os.MkdirAll(p.Entry, 0o700))
		must(w.t, os.WriteFile(filepath.Join(p.Entry, "CLAUDE.md"), []byte("entry\n"), 0o600))
		must(w.t, os.WriteFile(p.Plist, []byte("<plist/>\n"), 0o644))
		w.loaded[p.Label] = true
		w.states[entryName] = "online"
		must(w.t, os.MkdirAll(filepath.Join(p.ProjectsDir, projectDirName(realPath(p.Entry))), 0o700))
		must(w.t, os.WriteFile(filepath.Join(p.ProjectsDir, projectDirName(realPath(p.Entry)), "bridge-pointer.json"),
			[]byte(`{"environmentId":"env_entry1","sessionId":"session_entry0","source":"repl"}`), 0o600))
		w.serviceLogs(entryName)
		must(w.t, os.MkdirAll(filepath.Join(p.ProjectsDir, projectDirName(realPath(p.Data))+"-run-usage"), 0o700))
		if again {
			r.Stdout = "nestbox is already installed. The entry is online.\n"
		} else {
			w.trust(p.Entry, true)
			r.Stdout = "nestbox is installed. The entry is online as nb-live/entry in the Claude app.\n"
			r.Stderr = "warning: ~/.local/bin/nestbox is another file (or cannot be read), so it was left as it is\n"
		}
	case line == "status --verbose --json":
		if !w.loaded[p.Label] {
			r.Code, r.Stderr = 1, "error: the warden does not answer\n"
			return r
		}
		doc := map[string]any{"schema": 3, "host": w.l.cfg.HostName,
			"install": map[string]any{"system_service": map[string]any{"name": p.Label, "definition": p.Plist}}}
		w.tickExpiry()
		var folders []any
		for short, st := range w.states {
			row := map[string]any{"folder": short, "state": st, "expires": nil, "last_restart": w.answers.lastRestart(short, w.l.clk.Now())}
			if f := w.listed[short]; f != nil && !f.expiresAt.IsZero() {
				row["expires"] = map[string]any{"at": f.expiresAt, "action": f.action}
			}
			folders = append(folders, row)
		}
		doc["folders"] = folders
		events := []any{}
		if w.openEvent != "" {
			events = append(events, map[string]any{"id": "evt-1", "code": w.openEvent, "folder": workName, "what": "Something."})
		}
		doc["events"] = events
		b, _ := json.Marshal(doc)
		r.Stdout = string(b)
	case strings.HasPrefix(line, "add "):
		args := c.Args[2:]
		short := filepath.Base(args[0])
		by := "terminal"
		until, expires := "", ""
		if len(args) > 1 {
			until, expires = " until 2027-01-15 16:03", "Expires: removed when idle at 2027-01-15 16:03; nothing on disk is deleted\r\n"
		}
		r.Stdout = "Add " + args[0] + " as " + short + until + ", start its service\r\n  and trust everything under it.\r\n\r\n" +
			"Trust: the folder and everything under it, except git repositories nested in it.\r\n" + expires
		if n := len(args) - 1; args[n] == "--yes" && !w.answers.asksAnyway {
			args, by = args[:n], w.answers.yesBy
			if by == "" {
				by = "terminal, by --yes"
			}
		} else {
			r.Answered = 1
			r.Stdout += "Continue? [y/N] y\r\n"
		}
		w.changes = append(w.changes, changeRow{ID: "chg-" + short, Kind: "folder_add", Folder: short, State: "applied",
			AskedBy: "terminal", ConfirmedBy: by})
		path := args[0]
		f := &fakeFolder{path: realPath(path)}
		for i := 1; i+1 < len(args); i += 2 {
			switch args[i] {
			case "--expires":
				d, err := time.ParseDuration(args[i+1])
				must(w.t, err)
				f.expiresAt = w.l.clk.Now().Add(d)
			case "--expire-action":
				f.action = args[i+1]
			}
		}
		w.listed[short] = f
		w.added = append(w.added, short)
		w.states[short] = "starting"
		if w.neverOnline != short {
			w.states[short] = "online"
		}
		w.serviceLogs(short)
		w.mu.Unlock()
		w.trust(path, true)
		w.mu.Lock()
		r.Stdout += short + " is online in the Claude app.\r\n"
	case strings.HasPrefix(line, "disable "):
		r.Answered, w.states[workName] = 1, "disabled"
	case strings.HasPrefix(line, "enable "), strings.HasPrefix(line, "restart "):
		r.Answered, w.states[workName] = 1, "online"
		switch now := w.l.clk.Now(); {
		case strings.HasPrefix(line, "enable "): // it is online with its new process alone
			w.answers.restarts = append(w.answers.restarts, now)
		case !w.answers.deaf:
			w.answers.restart(now)
		}
	case strings.HasPrefix(line, "remove "):
		r.Answered = 1
		short := c.Args[2]
		f := w.listed[short]
		delete(w.states, short)
		delete(w.listed, short)
		if f != nil {
			w.mu.Unlock()
			w.trust(f.path, false)
			w.mu.Lock()
		}
	case line == "folders --json":
		w.tickExpiry()
		r.Stdout = w.listJSON()
	case line == "folders":
		r.Stdout = "FOLDER    PATH  STATE    EXPIRES           ON EXPIRY  DELIVER\n" +
			entryName + "  " + p.Entry + "  enabled  -  -  -\n"
		for _, short := range w.added {
			if f, ok := w.listed[short]; ok {
				exp, act := "-", "-"
				if !f.expiresAt.IsZero() {
					exp, act = f.expiresAt.Format("2006-01-02 15:04"), f.action
				}
				r.Stdout += short + "  " + f.path + "  enabled  " + exp + "  " + act + "  " + fmt.Sprint(len(f.items), " items") + "\n"
			}
		}
	case line == "status -v":
		r.Stdout = "host nb-live\n"
		for short := range w.states {
			r.Stdout += short + "  " + w.states[short] + "\n"
		}
	case line == "events --all --json":
		w.tickExpiry()
		b, _ := json.Marshal(map[string]any{"schema": 3, "rows": append([]map[string]any{}, w.events...)})
		r.Stdout = string(b)
	case line == "update":
		r.Stdout = "Checking for updates of nestbox and Claude Code.\r\nnestbox 0.5.0 is up to date.\r\nClaude Code 2.1.360 is up to date.\r\n"
	case strings.HasPrefix(line, "settings set folder.deliver "):
		f := w.listed[c.Args[len(c.Args)-1]]
		switch value := c.Args[4]; {
		case f == nil:
		case value == "--remove":
			f.items = nil
		case strings.Contains(value, `way = "automatic", session = "work/1"`):
			f.items = []any{map[string]any{"from": extAddress, "way": "automatic", "session": "work/1"}}
		default:
			f.items = append(f.items, map[string]any{"way": "next_turn"})
		}
		r.Stdout = "folder.deliver is [{ way = \"next_turn\" }] for mail.\n"
	case strings.HasPrefix(line, "settings set backup.destination "):
		r.Answered, w.dest = 1, c.Args[4]
		r.Stdout = "Set backup.destination to " + w.dest + "? [y/N] y\r\nbackup.destination is " + w.dest + ".\r\n"
	case line == "backup run":
		r.Stdout = w.backupRun()
	case line == "backup --json", line == "backup --json --verbose":
		st, last := map[string]any{"destination": w.dest}, map[string]any{"result": "ok"}
		if strings.HasSuffix(line, "--verbose") {
			st["schedule"] = "03:30"
			last["trigger"], last["destination"], last["run_dir"] = "request", w.dest, w.lastRun
			last["files"], last["copied"] = w.runFiles, w.runFiles
		}
		if w.lastRun != "" {
			st["last"] = last
		}
		b, _ := json.Marshal(st)
		r.Stdout = string(b)
	case strings.HasPrefix(line, "backup restore "):
		r.Answered = 1
		w.restore(c.Args[len(c.Args)-1])
		r.Stdout = "Restore folder work? [y/N] y\r\nwork is restored to " + c.Args[len(c.Args)-1] + ".\r\n"
	case line == "changes --all --json":
		b, _ := json.Marshal(map[string]any{"schema": 3, "rows": append([]changeRow{}, w.changes...)})
		r.Stdout = string(b)
	case line == "sessions --all --limit 0 --json":
		var rows []map[string]any
		for _, short := range append([]string{entryName}, w.added...) {
			rows = append(rows, map[string]any{"id": "cse_" + short + "0", "address": w.l.cfg.HostName + "/" + short + "/1",
				"title": nil, "folder": short, "state": "active"})
		}
		b, _ := json.Marshal(map[string]any{"schema": 3, "rows": rows})
		r.Stdout = string(b)
	case strings.HasPrefix(line, "uninstall"):
		r.Answered = 1
		w.uninstalled = true
		_ = os.RemoveAll(p.Data)
		if w.entryKept {
			_ = os.Remove(filepath.Join(p.Entry, "CLAUDE.md"))
		} else {
			_ = os.RemoveAll(p.Entry)
		}
		_ = os.Remove(p.Plist)
		w.loaded[p.Label] = false
		for k := range w.states {
			delete(w.states, k)
		}
		w.mu.Unlock()
		w.trust(p.Entry, false)
		w.mu.Lock()
		r.Stdout = "Continue? [y/N] y\r\nnestbox and its data are deleted.\r\n"
	default:
		r.Stdout = "output of " + line + "\n"
	}
	return r
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// ownerGlobal is the owner's global file the tests start from.
const ownerGlobal = `{
  "numStartups": 12,
  "remoteDialogSeen": true,
  "projects": {
    "/Users/you/notes": {
      "hasTrustDialogAccepted": true,
      "allowedTools": []
    },
    "/Users/you/web": {
      "hasTrustDialogAccepted": false
    }
  },
  "userID": "abc"
}
`

// newWorld makes a home, a run folder name under /tmp and a live run whose
// runner and launchd are the fake world.
func newWorld(t *testing.T) (*world, *live) {
	t.Helper()
	home := t.TempDir()
	for _, d := range []string{"Library/LaunchAgents", ".local/bin", ".claude"} {
		must(t, os.MkdirAll(filepath.Join(home, d), 0o700))
	}
	must(t, os.WriteFile(filepath.Join(home, "Library/LaunchAgents/nestbox.keeper.plist"), []byte("<plist/>\n"), 0o644))
	must(t, os.Symlink(filepath.Join(home, "Library/Application Support/nestbox/bin/nestbox"), filepath.Join(home, ".local/bin/nestbox")))
	must(t, os.WriteFile(filepath.Join(home, ".claude.json"), []byte(ownerGlobal), 0o600))
	must(t, os.WriteFile(filepath.Join(home, ".claude/.credentials.json"), []byte(`{"token":"x"}`), 0o600))
	must(t, os.MkdirAll(filepath.Join(home, ".claude/projects/-Users-you-notes"), 0o700))
	exe := filepath.Join(t.TempDir(), "nestbox")
	must(t, os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755))
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	root := "/tmp/nblive-test" + hex.EncodeToString(b)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	c := Config{Exe: exe, Root: root, HostName: "nb-live", Capture: filepath.Join(t.TempDir(), "capture.txt"),
		Home: home, AccountHome: home, UID: 501, OnlineWait: time.Minute, StepWait: time.Minute,
		InstallWait: time.Minute, Columns: 120, ExpireIn: 3 * time.Minute}
	var capture strings.Builder
	l := &live{cfg: c, p: PathsOf(c), clk: &fakeClock{now: time.Unix(1_800_000_000, 0)},
		environ: []string{"HOME=" + home, "PATH=/usr/bin:/bin", "CLAUDECODE=1", "AI_AGENT=claude-code", "NESTBOX_ROLE=entry", "COLUMNS=80"},
		out:     &capture, tell: &strings.Builder{}}
	w := &world{t: t, l: l, loaded: map[string]bool{}, states: map[string]string{}, ownerPID: "4242",
		listed: map[string]*fakeFolder{}}
	l.run, l.ld, l.procs = w, w, w
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("capture:\n%s", capture.String())
		}
	})
	return w, l
}

func captureOf(l *live) string { return fmt.Sprint(l.out) }

// The capture is a file that is handed on: whose the login is stays out of it.
func TestTheCaptureLeavesOutWhoseTheLoginIs(t *testing.T) {
	var b strings.Builder
	l := &live{out: &b}
	l.record("nestbox login", Result{Stdout: "Login:    valid\nAccount:  dana@example.com, Example Org (9032acc3)\nExpires:  unknown\n",
		Stderr: "for dana@example.com\n"})
	if s := b.String(); strings.Contains(s, "example.com") || strings.Contains(s, "Example Org") ||
		!strings.Contains(s, "1> Account:  <left out>\n1> Expires:  unknown") || !strings.Contains(s, "2> for <email>\n") {
		t.Fatalf("%s", s)
	}
}
