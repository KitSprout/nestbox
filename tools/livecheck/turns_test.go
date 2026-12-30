package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// turnFake plays the sessions, changes, settings and inbox of the instance
// for the turn steps, and gives each turn itself when the run pauses.
type turnFake struct {
	l  *live
	w  *world
	mu sync.Mutex
	// rows are the sessions by folder; busy how many reads of the list a
	// session still shows its turn under way after it was given; busyFor is
	// the value each turn starts with.
	rows    map[string][]*sessionRow
	busy    map[string]int
	busyFor int
	// noTurn: nobody gives the turns.
	noTurn bool
	// skew is added to the context the list gives, against the transcript.
	skew int64
	// model is the model the sessions run on.
	model   string
	changes []changeRow
	probe   string
	msgs    []messageRow
	// logs are the warden's records the turns made, one JSON line each;
	// noLog: the whoami request is not logged. transcript, when set, is
	// the entry session's transcript instead of the test data's.
	logs       []string
	noLog      bool
	transcript string
	// noChange: the session proposes no change in turn 2.
	noChange bool
	// noDelivery: the message is not brought into turn 6. fromOutside: another session
	// begins that turn, so it is not either. noSixth: nobody gives it; busySixth: the
	// session is at work instead. noMail: nobody opens the session of mail.
	noDelivery, fromOutside, noSixth, busySixth, noMail bool
	// early gives, when the run pauses for the key, the turns listed too,
	// as a person faster than the run does.
	early map[int][]int
	given map[int]bool
	// lag is for how many reads after a turn the plain list shows - in
	// CONTEXT and the folder's list gives no model or context, as the
	// program's list may right after a turn's end; tableLag and listLag
	// count them down.
	lag      int
	tableLag int
	listLag  map[string]int
}

// mailTranscript is a session's transcript whose turn got the message by
// the hook and named it in its reply.
const mailTranscript = `{"type":"user","isSidechain":false,"timestamp":"2026-12-18T09:10:00.000Z","message":{"role":"user","content":"Without calling any tool, reply."}}
{"type":"attachment","isSidechain":false,"attachment":{"type":"hook_additional_context","hookName":"UserPromptSubmit","content":["nestbox inbox: from nb-live/work/1: live-check-mail"]}}
{"type":"assistant","isSidechain":false,"timestamp":"2026-12-18T09:10:03.000Z","message":{"model":"claude-haiku-4-5-20251001","role":"assistant","content":[{"type":"text","text":"live-check-mail"}],"usage":{"input_tokens":6,"cache_creation_input_tokens":0,"cache_read_input_tokens":30000,"output_tokens":5}}}
`

func newTurnWorld(t *testing.T) (*world, *live, *turnFake) {
	t.Helper()
	w, l := newWorld(t)
	l.cfg.Turns, l.cfg.TurnWait = true, 2*time.Minute
	f := &turnFake{l: l, w: w, rows: map[string][]*sessionRow{}, busy: map[string]int{}, model: "claude-haiku-4-5-20251001",
		probe: "[]"}
	w.extra = f.answer
	l.giveTurn = f.turn
	l.openMail = func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.noMail {
			f.open(mailName, "cse_mail1")
		}
	}
	return w, l, f
}

func ptr[T any](v T) *T { return &v }

// open is the folder's first session, made when there is none, without a turn.
func (f *turnFake) open(folder, id string) {
	if len(f.rows[folder]) == 0 {
		addr := fmt.Sprintf("%s/%s/1", f.l.cfg.HostName, folder)
		f.rows[folder] = append(f.rows[folder], &sessionRow{ID: id, Address: &addr, Folder: folder, State: "active",
			Activity: "idle", Model: &f.model})
	}
}

// session is that session with another turn.
func (f *turnFake) session(folder, id string, n int) *sessionRow {
	f.open(folder, id)
	r := f.rows[folder][0]
	r.Turns++
	r.Activity = "working"
	f.busy[folder] = f.busyFor
	at := f.l.clk.Now().UTC()
	r.LastSignalAt = &at
	r.Context = &contextUse{UsedTokens: 32062 + f.skew, WindowTokens: ptr(int64(200000)), WindowSource: "default",
		Percent: ptr(float64(16)), ResponseAt: at}
	f.tableLag = f.lag
	if f.listLag == nil {
		f.listLag = map[string]int{}
	}
	f.listLag[folder] = f.lag
	return r
}

// turn gives the turn the run paused for, and the turns early lists with
// it; a turn is given once.
func (f *turnFake) turn(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noTurn {
		return
	}
	if f.given == nil {
		f.given = map[int]bool{}
	}
	for _, k := range append([]int{n}, f.early[n]...) {
		if !f.given[k] {
			f.given[k] = true
			if k == 5 && k != n {
				f.open(mailName, "cse_mail1") // who gives it early has opened it first, as the first pause says
			}
			f.give(k)
		}
	}
}

func (f *turnFake) give(n int) {
	now := f.l.clk.Now()
	entry := f.l.cfg.HostName + "/" + entryName + "/1"
	switch n {
	case 1:
		f.session(entryName, "cse_entry1", n)
		dir := filepath.Join(f.l.p.ProjectsDir, projectDirName(realPath(f.l.p.Entry)))
		b, err := os.ReadFile("testdata/transcript.jsonl")
		if err != nil {
			panic(err)
		}
		if f.transcript != "" {
			b = []byte(f.transcript)
		}
		_ = os.MkdirAll(dir, 0o700)
		_ = os.WriteFile(filepath.Join(dir, "5f0c2a8e-1111-4c1e-9a52-0d6c7e1f2a3b.jsonl"), b, 0o600)
		if !f.noLog {
			f.logs = append(f.logs, `{"v":1,"t":"`+f.l.clk.Now().UTC().Format("2006-01-02T15:04:05.000Z")+`","lvl":"info",`+
				`"comp":"core","op":"core.request","msg":"Timing.","cid":"c1","folder":"entry","session":"cse_entry1",`+
				`"dur_ms":3,"kind":"span","ok":true,"attr_op":"whoami","caller":"tool"}`)
		}
	case 2:
		f.session(entryName, "cse_entry1", n)
		if f.noChange {
			return
		}
		f.changes = append(f.changes, changeRow{ID: "k3m9", Kind: "setting", State: "pending",
			What: `blacklist.settings: [] -> ["livecheck.probe"]`, AskedBy: entry, CreatedAt: now})
	case 3:
		f.session(entryName, "cse_entry1", n)
		f.msgs = append(f.msgs, messageRow{ID: "msg-01JF5Z8Q3V", Kind: "message", State: "unclaimed", From: entry,
			To: f.l.cfg.HostName + "/" + workName, Text: pingText, CreatedAt: now})
	case 4:
		f.session(workName, "cse_work1", n)
		f.msgs[0].State, f.msgs[0].Session = "answered", "nb-live/work/1"
		f.msgs = append(f.msgs, messageRow{ID: "msg-01JF60AAAA", Kind: "reply", State: "unread",
			From: f.l.cfg.HostName + "/" + workName + "/1", To: entry, Text: pongText, ReplyTo: f.msgs[0].ID, CreatedAt: now})
	case 5:
		f.session(workName, "cse_work1", n)
		if len(f.rows[mailName]) == 0 {
			return // refused: there is no such session
		}
		f.msgs = append(f.msgs, messageRow{ID: "msg-01JF61MAIL", Kind: "message", State: "unread",
			From: f.l.cfg.HostName + "/" + workName + "/1", To: f.l.cfg.HostName + "/" + mailName, Text: mailText, CreatedAt: now})
	case 6:
		if f.noSixth {
			return
		}
		if f.busySixth {
			f.rows[mailName][0].Activity = "waiting"
			return
		}
		f.session(mailName, "cse_mail1", n)
		if f.noDelivery {
			return
		}
		if f.fromOutside {
			f.keepMail(strings.Replace(mailTranscript, `"content":"Without`, `"content":"<cross-session-message from-session=\"s\">\nWithout`, 1))
			return
		}
		m := &f.msgs[len(f.msgs)-1]
		m.State, m.Session, m.ChangedAt = "read", "nb-live/mail/1", now
		f.keepMail(mailTranscript)
	case 7:
		f.session(workName, "cse_work1", n)
		f.w.mu.Lock()
		defer f.w.mu.Unlock()
		work, e := f.l.cfg.HostName+"/"+workName+"/1", &f.w.ext
		id := e.write(messageRow{Kind: "message", State: "unread", From: work, To: extAddress, Text: jobText, CreatedAt: now})
		f.w.hand(e.find(id), "", "")
		if !e.silent {
			e.find(id).State = "answered"
			e.write(messageRow{Kind: "reply", State: "unread", From: extAddress, To: work, Text: donePrefix + jobText, ReplyTo: id,
				CreatedAt: now, Next: &nextStep{What: "next_turn"}})
		}
	}
}

func (f *turnFake) keepMail(transcript string) {
	dir := filepath.Join(f.l.p.ProjectsDir, projectDirName(realPath(f.l.p.Mail)))
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "7a1b2c3d-2222-4c1e-9a52-0d6c7e1f2a3b.jsonl"), []byte(transcript), 0o600)
}

func js(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// answer gives the commands of the turn steps their answers.
func (f *turnFake) answer(line string) (Result, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ok := func(out string) (Result, bool) { return Result{Stdout: out}, true }
	switch {
	case strings.HasPrefix(line, "logs --comp core --folder ") && strings.HasSuffix(line, " --json"):
		// An older record, before the pause, of another session.
		old := `{"v":1,"t":"2020-01-01T00:00:00.000Z","op":"core.request","kind":"span","session":"cse_entry1","attr_op":"whoami"}`
		return ok(strings.Join(append([]string{old}, f.logs...), "\n") + "\n")
	case strings.HasPrefix(line, "sessions --folder ") && strings.HasSuffix(line, " --json"):
		folder := strings.Fields(line)[2]
		var rows []sessionRow
		for _, r := range f.rows[folder] {
			if r.Activity == "working" {
				if f.busy[folder] > 0 {
					f.busy[folder]--
				} else {
					r.Activity = "idle"
				}
			}
			row := *r
			if f.listLag[folder] > 0 {
				row.Model, row.Context = nil, nil
			}
			rows = append(rows, row)
		}
		if f.listLag[folder] > 0 {
			f.listLag[folder]--
		}
		return ok(js(map[string]any{"schema": 1, "host": f.l.cfg.HostName, "truncated": false, "total": len(rows),
			"rows": append([]sessionRow{}, rows...)}))
	case line == "sessions":
		out := "ADDRESS          TITLE  STATE  CONTEXT  CACHE  LAST ACTIVE\n"
		for _, folder := range []string{entryName, workName, mailName} {
			for _, r := range f.rows[folder] {
				cell := "-"
				if f.tableLag == 0 && r.Context != nil {
					cell = fmt.Sprintf("75k (%.1f%%)", *r.Context.Percent)
				}
				out += fmt.Sprintf("%s  -  idle  %s  59m  2026-12-18 09:00\n", strings.TrimPrefix(str(r.Address), f.l.cfg.HostName+"/"), cell) // its own host's name is left out
			}
		}
		if f.tableLag > 0 {
			f.tableLag--
		}
		return ok(out)
	case strings.HasPrefix(line, "sessions ") && strings.HasSuffix(line, " --json") && !strings.HasPrefix(line, "sessions --"):
		addr := strings.Fields(line)[1]
		for _, rows := range f.rows {
			for _, r := range rows {
				if str(r.Address) == addr || r.ID == addr {
					return ok(js(map[string]any{"schema": 3, "rows": []sessionRow{*r}}))
				}
			}
		}
		return Result{Code: 1, Stderr: "error: No session has the address or id \"" + addr + "\".\n"}, true
	case line == "changes --json", line == "changes --all --json":
		f.w.mu.Lock()
		out := append([]changeRow{}, f.w.changes...)
		f.w.mu.Unlock()
		for _, c := range f.changes {
			if c.State == "pending" || strings.Contains(line, "--all") {
				out = append(out, c)
			}
		}
		return ok(js(map[string]any{"schema": 3, "rows": append([]changeRow{}, out...)}))
	case line == "changes", line == "changes --all":
		out := "ID    STATE    FOLDER  DESCRIPTION  FROM\n"
		for _, c := range f.changes {
			out += c.ID + "  " + c.State + "  -  " + c.What + "  " + c.AskedBy + "\n"
		}
		return ok(out)
	case strings.HasPrefix(line, "changes confirm "):
		for i := range f.changes {
			if f.changes[i].ID == strings.Fields(line)[2] {
				f.changes[i].State, f.changes[i].ConfirmedBy = "applied", "terminal"
				f.probe = `["livecheck.probe"]`
			}
		}
		return Result{Stdout: "Set blacklist.settings? [y/N] y\r\nApplied.\r\n", Answered: 1}, true
	case line == "settings --json":
		return ok(js(map[string]any{"schema": 3, "folder": nil, "nestbox": []map[string]any{
			{"key": "backup.destination", "value": nil, "level": "default"}, f.w.unattended(), {"key": probeKey, "value": json.RawMessage(f.probe), "level": "host"}}}))
	case line == "settings":
		return ok("host_name = nb-live\n" + probeKey + " = " + f.probe + "\n")
	case line == "settings set "+probeKey+" []":
		f.probe = "[]"
		return Result{Stdout: "Set blacklist.settings to [] (was [\"livecheck.probe\"]), at once? [y/N] y\r\n", Answered: 1}, true
	case strings.HasPrefix(line, "inbox ") && !strings.HasPrefix(line, "inbox mark "):
		all := strings.Contains(line, "--all")
		folder := workName
		if fl := strings.Fields(line); len(fl) > 2 && fl[1] == "--folder" {
			folder = fl[2]
		}
		var out []messageRow
		for _, m := range f.msgs {
			if all || strings.HasSuffix(m.To, "/"+folder) && m.State != "done" {
				out = append(out, m)
			}
		}
		if strings.HasSuffix(line, "--json") {
			f.w.mu.Lock()
			out = append(out, f.w.extMessages(line)...)
			f.w.mu.Unlock()
			return ok(js(map[string]any{"schema": 3, "rows": append([]messageRow{}, out...), "total": len(out)}))
		}
		s := "ID  STATE  FROM  TO  RECEIVED  SESSION  TEXT\n"
		for _, m := range out {
			s += m.ID + "  " + m.State + "  " + m.From + "  " + m.To + "  -  -  " + m.Text + "\n"
		}
		return ok(s)
	}
	return Result{}, false
}

// With --turns the four turn steps run after add and before disable, each
// pausing with its prompt, and the run passes against the fake.
func TestTheTurnStepsRunBetweenAddAndDisable(t *testing.T) {
	w, l, _ := newTurnWorld(t)
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	order := []string{"nestbox add", "nestbox sessions --folder entry --verbose --json", "nestbox logs --comp core --folder entry --since 2m --json",
		"nestbox sessions nb-live/entry/1 --verbose --json",
		"nestbox changes confirm k3m9", "nestbox settings set blacklist.settings []", "nestbox inbox --folder work --all --verbose --json",
		"nestbox sessions --folder work --verbose --json", "nestbox inbox --all --verbose --json", "nestbox disable work"}
	i := 0
	for _, c := range w.calls {
		if i < len(order) && strings.HasPrefix(c, order[i]) {
			i++
		}
	}
	if i != len(order) {
		t.Fatalf("out of order at %q:\n%s", order[i], strings.Join(w.calls, "\n"))
	}
	cap, tell := captureOf(l), fmt.Sprint(l.tell)
	for _, p := range turnPrompts {
		if !strings.Contains(cap, "prompt: "+p) || !strings.Contains(tell, "prompt: "+p) {
			t.Errorf("the prompt %q was not shown", p)
		}
	}
	for _, want := range []string{"PAUSE for turn 1 of 7: give a new session of entry (none is listed now)",
		"PAUSE for turn 2 of 7: give the session nb-live/entry/1", "PAUSE for turn 4 of 7: give a new session of work",
		"PAUSE for turn 5 of 7: give the session nb-live/work/1", "PAUSE for turn 6 of 7: give the session nb-live/mail/1",
		"PAUSE before turn 5: open a session of nb-live/mail in the Claude app", "the session nb-live/mail/1 was opened",
		"Type it there yourself: with a turn that another session or a program begins",
		"In the Claude app, find it by the Remote Control environment nb-live/entry, not by its title: a session's\n" +
			"title can change after its first prompt.",
		"nestbox's logs hold a whoami request by nb-live/entry/1 (id cse_entry1) since ",
		"the folder's only transcript", "its last main-thread reply: 32062 tokens", "the change proposed: k3m9, from nb-live/entry/1"} {
		if !strings.Contains(cap, want) {
			t.Errorf("the capture lacks %q", want)
		}
	}
}

// A turn nobody gives fails its step after the turn wait, says what was
// seen, ends the steps and still cleans up.
func TestATurnThatDoesNotEndFailsAfterTheWaitAndTheRunCleansUp(t *testing.T) {
	w, l, f := newTurnWorld(t)
	f.noTurn = true
	if code := l.Run(context.Background()); code != 1 {
		t.Fatalf("exit %d", code)
	}
	failed := strings.Join(l.failed, "\n")
	if !strings.Contains(failed, "turn 1: the entry calls whoami: no turn of a session of entry ended within 2m0s; last seen: no session listed") {
		t.Fatalf("failures: %s", failed)
	}
	if w.called("nestbox disable") || w.called("nestbox changes confirm") {
		t.Errorf("the steps went on after the turn that did not end")
	}
	if !w.called("nestbox uninstall --purge") {
		t.Errorf("the clean-up did not uninstall")
	}
	if _, err := os.Lstat(l.p.Root); err == nil {
		t.Errorf("the run folder is still there")
	}
}

// The wait reads the list until the session that took the turn is idle
// again, and says how long it took.
func TestTheWaitPollsUntilTheTurnEnds(t *testing.T) {
	_, l, f := newTurnWorld(t)
	f.busyFor = 3
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d: %v", code, l.failed)
	}
	if !strings.Contains(captureOf(l), "the turn ended 15s after the pause: nb-live/entry/1 (id cse_entry1) turns 1, activity idle") {
		t.Errorf("the capture does not say the turn ended after three reads:\n%s", captureOf(l))
	}
}

// A context figure that differs from the transcript's fails turn 1, and the
// steps go on: the turn itself ended.
func TestAContextThatDiffersFromTheTranscriptFails(t *testing.T) {
	w, l, f := newTurnWorld(t)
	f.skew = 1
	l.Run(context.Background())
	if !strings.Contains(strings.Join(l.failed, "\n"), "context.used_tokens is 32063; the transcript's last main-thread reply gives 32062") {
		t.Fatalf("failures: %v", l.failed)
	}
	if !w.called("nestbox changes confirm") {
		t.Errorf("the steps ended after a check that failed")
	}
}

// The turn's end: more turns (or a newer reply) and idle; a turn still
// under way, or a session that only appeared, is not one.
func TestTurnEnded(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	base := map[string]sessionRow{"a": {ID: "a", Turns: 1, Activity: "idle", Context: &contextUse{ResponseAt: at}}}
	cases := []struct {
		name string
		row  sessionRow
		done bool
	}{
		{"unchanged", sessionRow{ID: "a", Turns: 1, Activity: "idle", Context: &contextUse{ResponseAt: at}}, false},
		{"under way", sessionRow{ID: "a", Turns: 2, Activity: "working"}, false},
		{"ended", sessionRow{ID: "a", Turns: 2, Activity: "idle"}, true},
		{"a newer reply, the prompt not counted", sessionRow{ID: "a", Turns: 1, Activity: "idle",
			Context: &contextUse{ResponseAt: at.Add(time.Second)}}, true},
		{"a new session, no turn yet", sessionRow{ID: "b", Turns: 0, Activity: "idle"}, false},
		{"a new session after its turn", sessionRow{ID: "b", Turns: 1, Activity: "idle"}, true},
		{"waiting for the user", sessionRow{ID: "b", Turns: 1, Activity: "waiting"}, false},
	}
	for _, c := range cases {
		_, seen, done := turnEnded(sessionsDoc{Sessions: []sessionRow{c.row}}, base)
		if done != c.done {
			t.Errorf("%s: done %v (seen %s)", c.name, done, seen)
		}
	}
	if _, seen, _ := turnEnded(sessionsDoc{}, base); seen != "no session listed" {
		t.Errorf("an empty list: %q", seen)
	}
}

// The figure is the last main-thread reply's input + cache creation + cache
// read, as nestbox counts it; a subagent's reply and a synthetic one are
// not read.
func TestTheTranscriptsFigure(t *testing.T) {
	fig, err := lastContext("testdata/transcript.jsonl")
	if err != nil || fig.Used != 6+312+31744 || fig.Model != "claude-haiku-4-5-20251001" || fig.At.Second() != 5 {
		t.Fatalf("figure %+v, error %v", fig, err)
	}
	empty := filepath.Join(t.TempDir(), "t.jsonl")
	must(t, os.WriteFile(empty, []byte(`{"type":"user","message":{"content":"x"}}`+"\n"), 0o600))
	if _, err := lastContext(empty); err == nil {
		t.Errorf("a transcript with no reply gave a figure")
	}
}

// The checks on the forms the program prints.
func TestTheTurnChecksOnSampleOutputs(t *testing.T) {
	list := "ADDRESS          TITLE               STATE    CONTEXT       CACHE  LAST ACTIVE\n" +
		"entry/1  Call the nestbox …  idle     75k (18.7%)   59m    2026-12-18 09:00\n" +
		"entry/3  Call the nestbox …  idle     45k           cold   2026-12-18 09:00\n" +
		"other/work/1   -                   unknown  -             -      2026-12-18 09:01\n"
	if p := contextColumn(list, "nb-live/entry/1", "nb-live"); p != nil {
		t.Errorf("entry: %v", p)
	}
	if p := contextColumn(list, "nb-live/entry/3", "nb-live"); p != nil {
		t.Errorf("entry without a known window: %v", p)
	}
	if p := contextColumn(list, "other/work/1", "nb-live"); len(p) != 1 || !strings.Contains(p[0], "no number in CONTEXT") {
		t.Errorf("work: %v", p)
	}
	if p := contextColumn(list, "nb-live/entry/2", "nb-live"); len(p) != 1 || !strings.Contains(p[0], "does not list") {
		t.Errorf("absent: %v", p)
	}

	one := `{"schema":1,"host":"nb-live","observed_at":"2026-12-18T09:02:00Z","truncated":false,"total":1,"rows":[` +
		`{"id":"cse_01","address":"nb-live/entry/1","title":null,"folder":"entry","kind":"service","state":"active",` +
		`"activity":"idle","last_signal_at":"2026-12-18T09:00:06Z","started_at":"2026-12-18T08:59:00Z","ended_at":null,` +
		`"turns":1,"model":"claude-haiku-4-5-20251001","context":{"used_tokens":32062,"window_tokens":200000,` +
		`"window_source":"default","percent":16,"response_at":"2026-12-18T09:00:05.81Z"}}]}`
	d, err := parseSessions(one)
	if err != nil || len(d.Sessions) != 1 {
		t.Fatal(err)
	}
	fig := figure{Used: 32062}
	if p := contextProblems(d.Sessions[0], fig); p != nil {
		t.Errorf("a matching context: %v", p)
	}
	unknown := strings.Replace(strings.Replace(one, `"window_tokens":200000`, `"window_tokens":null`, 1), `"default"`, `"unknown"`, 1)
	d, _ = parseSessions(unknown)
	if p := contextProblems(d.Sessions[0], fig); len(p) != 2 {
		t.Errorf("an unknown window: %v", p)
	}

	changes := `{"schema":3,"rows":[{"id":"k3m9","kind":"setting","target":"host.toml","state":"pending",` +
		`"what":"blacklist.settings: [] -> [\"livecheck.probe\"]","asked_by":"nb-live/entry/1","confirmed_by":null,` +
		`"created_at":"2026-12-18T09:03:00Z","expires_at":"2026-12-19T09:03:00Z"}]}`
	cd, _ := parseChanges(changes)
	if c, p := pendingProbe(cd, "nb-live/entry/1"); c.ID != "k3m9" || p != nil {
		t.Errorf("pending: %+v %v", c, p)
	}
	if _, p := pendingProbe(cd, "nb-live/entry/2"); len(p) != 1 || !strings.Contains(p[0], "not the session nb-live/entry/2") {
		t.Errorf("from another session: %v", p)
	}
	if _, p := pendingProbe(changesDoc{}, "nb-live/entry/1"); len(p) != 1 {
		t.Errorf("none pending: %v", p)
	}
	applied := strings.Replace(changes, `"state":"pending"`, `"state":"applied"`, 1)
	applied = strings.Replace(applied, `"confirmed_by":null`, `"confirmed_by":"terminal"`, 1)
	cd, _ = parseChanges(applied)
	if _, p := appliedBy(cd, "k3m9"); p != nil {
		t.Errorf("applied: %v", p)
	}
	cd, _ = parseChanges(strings.Replace(applied, `"terminal"`, `"nb-live/entry/1"`, 1))
	if _, p := appliedBy(cd, "k3m9"); len(p) != 1 || !strings.Contains(p[0], "not the terminal") {
		t.Errorf("confirmed in the session: %v", p)
	}

	settings := `{"schema":3,"folder":null,"nestbox":[{"key":"blacklist.settings","value":["livecheck.probe"],"level":"host"}],"folders":[]}`
	if probeIs(settings, true) != nil || probeIs(settings, false) == nil {
		t.Errorf("the probe in the setting")
	}
	if p := probeIs(`{"nestbox":[]}`, true); len(p) != 1 {
		t.Errorf("no key: %v", p)
	}

	inbox := `{"schema":3,"rows":[{"id":"msg-01","kind":"message",` +
		`"created_at":"2026-12-18T09:05:00Z",` +
		`"state":"unread","state_changed_at":"2026-12-18T09:05:00Z","from":"nb-live/entry/1","to":"nb-live/work","excerpt":"live-check-ping"}],"total":1}`
	id, _ := parseInbox(inbox)
	if m, p := pingOf(id, "nb-live/entry/1"); m.ID != "msg-01" || p != nil {
		t.Errorf("the ping: %+v %v", m, p)
	}
	if _, p := pingOf(id, "nb-live/entry/2"); len(p) != 1 {
		t.Errorf("another sender: %v", p)
	}
	all := `{"schema":3,"rows":[{"id":"msg-02","kind":"reply","reply_to":"msg-01","state":"unread","from":"nb-live/work/1",` +
		`"to":"nb-live/entry/1","excerpt":"live-check-pong"},{"id":"msg-01","kind":"message","state":"read","from":"nb-live/entry/1",` +
		`"to":"nb-live/work","excerpt":"live-check-ping"}],"total":2}`
	id, _ = parseInbox(all)
	if p := replyOf(id, "msg-01", "nb-live"); p != nil {
		t.Errorf("the reply: %v", p)
	}
	id, _ = parseInbox(strings.Replace(strings.Replace(all, `"state":"read"`, `"state":"unread"`, 1), `"reply_to":"msg-01",`, "", 1))
	if p := replyOf(id, "msg-01", "nb-live"); len(p) != 2 {
		t.Errorf("no reply, still unread: %v", p)
	}
}

// The plan lists the turn steps, their prompts, pauses and checks only with
// --turns; without it no step gives a prompt.
func TestThePlanWithAndWithoutTheTurnSteps(t *testing.T) {
	for _, on := range []bool{false, true} {
		w, l := newWorld(t)
		l.cfg.Turns, l.cfg.TurnWait = on, 10*time.Minute
		var b strings.Builder
		l.plan(&b)
		plan := b.String()
		if len(w.calls) != 0 {
			t.Fatalf("the plan ran %v", w.calls)
		}
		for _, p := range turnPrompts {
			if strings.Contains(plan, p) != on {
				t.Errorf("turns %v: the prompt %q shown %v", on, p, !on)
			}
		}
		for _, want := range []string{"PAUSE: give the entry's session", "sessions --folder entry --verbose --json every 5s, up to 10m0s",
			"changes confirm <id>  [terminal, yes typed]", "settings set blacklist.settings []", "inbox --all --verbose --json",
			"turn 4: work reads the message and replies"} {
			if strings.Contains(plan, want) != on {
				t.Errorf("turns %v: %q shown %v", on, want, !on)
			}
		}
		if on == strings.Contains(plan, "Turn steps: off") {
			t.Errorf("turns %v: the plan says the turn steps are off: %v", on, !on)
		}
	}
}

// --model writes the model into both folders' own settings file before
// install; uninstall then leaves the entry folder with that file only, which
// passes, and the clean-up removes it with the run folder.
func TestTheModelIsWrittenIntoBothFoldersBeforeInstall(t *testing.T) {
	w, l, _ := newTurnWorld(t)
	l.cfg.Model = "haiku"
	var seen []string
	orig := w.extra
	w.extra = func(line string) (Result, bool) {
		if strings.HasPrefix(line, "install --entry") {
			for _, f := range l.modelFiles() {
				b, _ := os.ReadFile(f)
				seen = append(seen, string(b))
			}
		}
		return orig(line)
	}
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d: %v", code, l.failed)
	}
	model := "{\n  \"model\": \"haiku\"\n}\n"
	work := "{\n  \"model\": \"haiku\",\n  \"autoMemoryDirectory\": \"" + realPath(l.p.Memory) + "\"\n}\n"
	if len(seen) != 3 || seen[0] != model || seen[1] != work || seen[2] != model {
		t.Fatalf("the settings files at install: %q", seen)
	}
	if _, err := os.Lstat(l.p.Root); err == nil {
		t.Errorf("the run folder is still there")
	}
	// Another model than the sessions ran on fails the turns that start a
	// folder's session.
	_, l, _ = newTurnWorld(t)
	l.cfg.Model = "sonnet"
	l.Run(context.Background())
	if n := strings.Count(strings.Join(l.failed, "\n"), `ran on model "claude-haiku-4-5-20251001", not sonnet`); n != 3 {
		t.Errorf("model failures %d: %v", n, l.failed)
	}
}

// After uninstall, with --model, anything in the entry folder but the
// run's settings file is a failure; without --model the folder must be gone.
func TestWhatIsLeftOfTheEntryFolder(t *testing.T) {
	_, l := newWorld(t)
	l.cfg.Model = "haiku"
	must(t, os.MkdirAll(filepath.Join(l.p.Entry, ".claude"), 0o700))
	must(t, os.WriteFile(filepath.Join(l.p.Entry, ".claude", "settings.json"), []byte("{}"), 0o600))
	if p := l.entryLeft("is still there"); p != nil {
		t.Errorf("only the settings file: %v", p)
	}
	must(t, os.WriteFile(filepath.Join(l.p.Entry, "CLAUDE.md"), nil, 0o600))
	if p := l.entryLeft("is still there"); len(p) != 1 || !strings.Contains(p[0], "CLAUDE.md") {
		t.Errorf("a file of the program's: %v", p)
	}
	l.cfg.Model = ""
	if p := l.entryLeft("is still there"); len(p) != 1 || p[0] != l.p.Entry+" is still there" {
		t.Errorf("without --model: %v", p)
	}
}

// The command line takes the flags; a model name of another form is a usage
// error.
func TestTheTurnFlagsOnTheCommandLine(t *testing.T) {
	var out, errb strings.Builder
	code := mainWith([]string{"--nestbox", "/x/nestbox", "--root", "/tmp/nblive-dry", "--turns", "--model", "haiku", "--dry-run"}, &out, &errb)
	if code != 0 || !strings.Contains(out.String(), turnPrompts[0]) || !strings.Contains(out.String(), `{"model": "haiku"}`) {
		t.Fatalf("exit %d\n%s%s", code, out.String(), errb.String())
	}
	if code := mainWith([]string{"--nestbox", "/x/nestbox", "--model", "haiku; rm", "--dry-run"}, &out, &errb); code != 2 {
		t.Errorf("a bad model name: exit %d", code)
	}
}

// A transcript whose last turn answered without calling the tool.
const noCallTranscript = `{"type":"user","isSidechain":false,"timestamp":"2026-12-18T09:00:00.000Z","message":{"role":"user","content":"Call the nestbox tool whoami and reply with its output only."}}
{"type":"assistant","isSidechain":false,"timestamp":"2026-12-18T09:00:03.000Z","message":{"model":"claude-haiku-4-5-20251001","role":"assistant","content":[{"type":"text","text":"I do not have a tool named whoami.\nShall I list the tools?"}],"usage":{"input_tokens":6,"cache_creation_input_tokens":312,"cache_read_input_tokens":31744,"output_tokens":20}}}
`

// Turn 1 passes only when nestbox's logs hold the session's whoami request
// after the pause: a session that answered without calling the tool fails
// with what it said, and a call its transcript shows but the logs do not
// fails as such. The steps go on: the turn itself ended.
func TestTurnOneChecksTheSessionCalledTheTool(t *testing.T) {
	w, l, f := newTurnWorld(t)
	f.noLog, f.transcript = true, noCallTranscript
	l.Run(context.Background())
	failed := strings.Join(l.failed, "\n")
	if !strings.Contains(failed, "turn 1: the entry calls whoami: nb-live/entry/1 answered without calling whoami; "+
		"it said: I do not have a tool named whoami. ...") {
		t.Fatalf("failures: %s", failed)
	}
	if !w.called("nestbox changes confirm") {
		t.Errorf("the steps ended after a check that failed")
	}

	_, l, f = newTurnWorld(t)
	f.noLog = true
	l.Run(context.Background())
	if failed := strings.Join(l.failed, "\n"); !strings.Contains(failed, "nb-live/entry/1 called whoami, as its transcript shows, "+
		"but nestbox's logs hold no whoami request by it since ") {
		t.Fatalf("failures: %s", failed)
	}
}

// A turn whose records lack what the prompt asked fails with the session's
// last reply.
func TestATurnWithoutItsRecordSaysWhatTheSessionSaid(t *testing.T) {
	_, l, f := newTurnWorld(t)
	f.noChange = true
	l.Run(context.Background())
	failed := strings.Join(l.failed, "\n")
	if !strings.Contains(failed, "changes lists 0 pending changes, not one") || !strings.Contains(failed, `it said: {"schema":1}`) {
		t.Fatalf("failures: %s", failed)
	}
}

// The pause names each session by its address and its title now.
func TestThePauseNamesTheSessionByAddressAndTitle(t *testing.T) {
	_, l := newWorld(t)
	l.cfg.TurnWait = time.Minute
	rows := []sessionRow{{ID: "a", Address: ptr("nb-live/entry/1"), Title: ptr("Call the nestbox tool")},
		{ID: "b", Address: ptr("nb-live/entry/2")}}
	l.pause(2, entryName, "nb-live/entry/1", rows)
	l.pause(1, entryName, "", rows)
	got := captureOf(l)
	for _, want := range []string{`give the session nb-live/entry/1, titled "Call the nestbox tool" now this one-line prompt, unless you gave it already:`,
		`give one session of entry (listed now: nb-live/entry/1, titled "Call the nestbox tool" now; nb-live/entry/2) this`} {
		if !strings.Contains(got, want) {
			t.Errorf("the pause lacks %q:\n%s", want, got)
		}
	}
}

// The last turn of a transcript: the tools called after the last prompt and
// the last text; a tool result is no prompt.
func TestTheLastTurnOfATranscript(t *testing.T) {
	tr, err := lastTurn("testdata/transcript.jsonl")
	if err != nil || !tr.called("whoami") || tr.called("inbox_send") || tr.Said != `{"schema":1}` {
		t.Fatalf("turn %+v, error %v", tr, err)
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	must(t, os.WriteFile(path, []byte(noCallTranscript), 0o600))
	if tr, _ := lastTurn(path); tr.called("whoami") || !strings.HasPrefix(tr.Said, "I do not have") {
		t.Fatalf("turn %+v", tr)
	}
	if got := oneLine(strings.Repeat("x", 200), 160); len(got) != 163 {
		t.Errorf("a long line cut to %d", len(got))
	}
}

// The logs' records: a request of the session after the pause, not before
// it nor of another session or operation.
func TestRequested(t *testing.T) {
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	rec := `{"v":1,"t":"2026-12-18T09:00:01.000Z","op":"core.request","kind":"span","session":"cse_a","attr_op":"whoami"}`
	if !requested("x\n"+rec+"\n", "cse_a", "whoami", at) {
		t.Error("the request is not found")
	}
	for _, c := range []struct {
		session, op string
		since       time.Time
	}{{"cse_b", "whoami", at}, {"cse_a", "inbox_send", at},
		{"cse_a", "whoami", at.Add(time.Minute)}} {
		if requested(rec, c.session, c.op, c.since) {
			t.Errorf("found for %+v", c)
		}
	}
}

// A person faster than the run: turns 5 and 6 given right after turn 4,
// before the run reached their pauses. Turn 5 is found by its message in
// nestbox's records, though the list read at turn 4's end already held its
// turn; turn 6 by the mail folder's turn since the turn steps began; both
// pass, the message already read when turn 5 is checked.
func TestTurnsGivenBeforeTheirPausesCount(t *testing.T) {
	_, l, f := newTurnWorld(t)
	f.early = map[int][]int{4: {5, 6}}
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	cap := captureOf(l)
	for _, want := range []string{
		"the turn's work is in nestbox's records (the message msg-01JF61MAIL written), and the session is idle after it",
		"the message msg-01JF61MAIL is already read, by nb-live/mail/1: the next turn was given before this check",
		"PAUSE for turn 6 of 7: give the session nb-live/mail/1 this one-line prompt, unless you gave it already:"} {
		if !strings.Contains(cap, want) {
			t.Errorf("the capture lacks %q", want)
		}
	}
}

// All prompts given one after another at the first pause: each turn is
// found, by its count or by its work in nestbox's records, and the run
// passes. The first pause lists them all and says they may be given in a row.
func TestAllPromptsGivenInARowPass(t *testing.T) {
	w, l, f := newTurnWorld(t)
	f.early = map[int][]int{1: {2, 3, 4, 5, 6, 7}}
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	cap, tell := captureOf(l), fmt.Sprint(l.tell)
	for _, want := range []string{"(the change k3m9 proposed)", "(the message msg-01JF5Z8Q3V written)",
		"the message msg-01JF5Z8Q3V is already read, by nb-live/work/1", "(the message msg-01JF61MAIL written)"} {
		if !strings.Contains(cap, want) {
			t.Errorf("the capture lacks %q", want)
		}
	}
	for i, p := range turnPrompts {
		if !strings.Contains(tell, fmt.Sprintf("%d. nb-live/%s, ", i+1, turnFolder(i+1))) || !strings.Contains(tell, "     "+p) {
			t.Errorf("the first pause does not list prompt %d", i+1)
		}
	}
	if !strings.Contains(tell, "You may give them one after another without waiting for this run") {
		t.Errorf("the first pause does not say the prompts may be given in a row:\n%s", tell)
	}
	if !w.called("nestbox changes confirm k3m9") {
		t.Errorf("the change was not confirmed")
	}
}

// The list may take a turn's figures a moment after the turn's end: the
// model is read from the session's own query, and the table's row is read
// again until it shows a number in CONTEXT, up to a bound; a number that
// never appears still fails.
func TestAListThatLagsTheTurnsEnd(t *testing.T) {
	_, l, f := newTurnWorld(t)
	l.cfg.Model = "haiku"
	f.lag = 3
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	if !strings.Contains(captureOf(l), "sessions showed a number in CONTEXT for nb-live/entry/1 3s after the first read") {
		t.Errorf("the capture does not say how long the table took:\n%s", captureOf(l))
	}

	_, l, f = newTurnWorld(t)
	f.lag = 100
	l.Run(context.Background())
	failed := strings.Join(l.failed, "\n")
	if !strings.Contains(failed, "turn 1: the entry calls whoami: sessions shows no number in CONTEXT for nb-live/entry/1") ||
		!strings.Contains(captureOf(l), "sessions showed no number in CONTEXT for nb-live/entry/1 within 15s") {
		t.Fatalf("failures: %s", failed)
	}
}

// The message comes in with a turn that the user begins. One from another session, or none
// at all, says nothing of nestbox: the step was not looked at, which is no failure, and the
// steps go on. A session that is at work then ends them as ever.
func TestASixthTurnThatNoPersonBeganIsNotLookedAt(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(f *turnFake)
		want string
	}{
		"another session's": {func(f *turnFake) { f.fromOutside = true }, "the turn was not begun by the user but from outside the session, as its transcript says; with a turn"},
		"nobody's":          {func(f *turnFake) { f.noSixth = true }, "nobody gave the session nb-live/mail/1 a turn within 2m0s; it needs one that a person begins"},
	} {
		w, l, f := newTurnWorld(t)
		c.set(f)
		if code := l.Run(context.Background()); code != 0 || len(l.notLooked) != 1 {
			t.Fatalf("%s: exit %d; failed: %v; not looked at: %v", name, code, l.failed, l.notLooked)
		}
		cap, tell := captureOf(l), fmt.Sprint(l.tell)
		if !strings.Contains(cap, "not looked at: "+c.want) || !strings.Contains(cap, "== result\nnot looked at: 1\n- turn 6: ") ||
			!strings.Contains(tell, "gets the message at its turn's start: not looked at\n") || !strings.Contains(tell, "every other check passed") ||
			strings.Contains(tell, "every check passed") {
			t.Errorf("%s: it is not said:\n%s", name, tell)
		}
		if !w.called("nestbox remove mail") || !strings.Contains(cap, "PAUSE for turn 7 of 7") {
			t.Errorf("%s: the steps ended", name)
		}
	}

	w, l, f := newTurnWorld(t)
	f.busySixth = true
	if code := l.Run(context.Background()); code != 1 || len(l.notLooked) != 0 || w.called("nestbox remove mail") {
		t.Errorf("a turn under way: exit %d, %v, %v", code, l.failed, l.notLooked)
	}
	_, l, f = newTurnWorld(t)
	f.noDelivery = true
	if code := l.Run(context.Background()); code != 1 || len(l.notLooked) != 0 {
		t.Errorf("the user's turn without the message: exit %d, %v", code, l.notLooked)
	}
}

// Turn 5 sends to a session that has to be there: with none opened the step fails before
// its prompt is asked for, and the run cleans up.
func TestTurnFiveIsNotAskedForWithoutItsSession(t *testing.T) {
	w, l, f := newTurnWorld(t)
	f.noMail = true
	if code := l.Run(context.Background()); code != 1 || !strings.Contains(strings.Join(l.failed, "\n"), "nobody opened the session nb-live/mail/1 within 2m0s, so turn 5 has nobody to send to; listed: none") {
		t.Fatalf("exit %d: %v", code, l.failed)
	}
	if strings.Contains(captureOf(l), "PAUSE for turn 5") || !w.called("nestbox uninstall --purge") {
		t.Error("its prompt was asked for, or the run did not clean up")
	}
}

// Who began the last turn, by the marks and the words of its prompt's record.
func TestWhoBeganTheLastTurn(t *testing.T) {
	const answer = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`
	const users = `{"type":"user","message":{"role":"user","content":"hello"}}`
	for in, outside := range map[string]bool{
		users: false,
		`{"type":"user","promptSource":"system","message":{"content":"x"}}`:                                            true,
		`{"type":"user","isMeta":true,"message":{"content":"x"}}`:                                                      true,
		`{"type":"user","message":{"content":[{"type":"text","text":"<cross-session-message from-session=\"a\">x"}]}}`: true,
		`{"type":"user","message":{"content":"Another Claude session sent a message:\nx"}}`:                            true,
		users + "\n" + `{"type":"user","isMeta":true,"message":{"content":"Claude Code's own"}}`:                       false,
		users + "\n" + answer + "\n" + `{"type":"user","isMeta":true,"message":{"content":"a line"}}`:                  true,
		`{"type":"user","isMeta":true,"message":{"content":"a line"}}` + "\n" + answer + "\n" + users:                  false,
	} {
		path := filepath.Join(t.TempDir(), "t.jsonl")
		must(t, os.WriteFile(path, []byte(in+"\n"+answer+"\n"), 0o600))
		if got, err := lastTurn(path); err != nil || got.Outside != outside {
			t.Errorf("%s: %+v %v", in, got, err)
		}
	}
}
