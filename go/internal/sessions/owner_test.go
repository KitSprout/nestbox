package sessions_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/sessions"
	"nestbox/internal/store"
)

func ownerLine(session, organization string) string {
	return `{"type":"session-owner","sessionId":"` + session + `","accountUuid":"u","organizationUuid":"` + organization + `","via":"login"}`
}

// ownerOf is whose the session is as recorded: the name of the organisation, "" for not
// known.
func (w *world) ownerOf(id string) string {
	w.t.Helper()
	var hash string
	if err := w.v.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT organization FROM sessions WHERE id = ?`, id).Scan(&hash)
	}); err != nil {
		w.t.Fatal(err)
	}
	for _, name := range []string{"acme", "other"} {
		if hash == claudecli.HashID(name) {
			return name
		}
	}
	return hash
}

func (w *world) wantOwner(when, id, want string) {
	w.t.Helper()
	if got := w.ownerOf(id); got != want {
		w.t.Errorf("%s: %s is of %q, want %q", when, id, got, want)
	}
}

func (w *world) inUse(organization string) {
	w.v.c.Publish(facts.SetAccount(claudecli.HashID(organization)))
}

func TestASessionIsOfTheAccountItWasBegunUnderWhoeverGoesOnWithIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	tr := w.transcript("local-a", titleLine("web/1"))
	p := map[string]string{"transcript_path": tr, "session_id": "local-a", "prompt": "hello"}
	w.Signal("web", "cse_a", "SessionStart", p)
	w.wantOwner("before its transcript says it", "cse_a", "")
	appendLines(t, tr, ownerLine("local-a", "acme"), userLine)
	w.Signal("web", "cse_a", "PreToolUse", p)
	w.wantOwner("at a signal that reads no title", "cse_a", "")
	w.Signal("web", "cse_a", "UserPromptSubmit", p)
	w.wantOwner("at the prompt", "cse_a", "acme")

	// Gone on with under another account; the transcript is written anew then.
	if err := os.WriteFile(tr, []byte(ownerLine("local-a", "other")+"\n"+userLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Signal("web", "cse_a", "Stop", p)
	w.Restart()
	w.serviceUp()
	w.Signal("web", "cse_a", "UserPromptSubmit", p)
	w.wantOwner("under another account", "cse_a", "acme")

	// Ended, and resumed with a transcript that is gone.
	w.Signal("web", "cse_a", "SessionEnd", p)
	if err := os.Remove(tr); err != nil {
		t.Fatal(err)
	}
	w.Signal("web", "cse_a", "SessionStart", p)
	w.wantOwner("its transcript gone", "cse_a", "acme")
}

func TestASessionOpenedByHandHasItsAccountToo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	tr := w.transcript("local-h", ownerLine("local-h", "acme"), userLine)
	for _, ev := range []string{"SessionStart", "SessionEnd"} {
		if r := w.Call(coretest.HandHookOf("pid:777", ev), false, coredecl.OpSignal, coredecl.SignalArgs{Event: ev,
			Payload: json.RawMessage(`{"transcript_path":"` + tr + `","session_id":"local-h","cwd":"/srv/web"}`)}); !r.OK {
			t.Fatal(r.Error)
		}
		w.wantOwner(ev, "local-h", "acme")
	}
}

// earlier records n sessions as an earlier version left them, each with a transcript
// under the config folder that text gives; one of "" has none.
func (w *world) earlier(n int, text func(i int, local string) string) {
	w.t.Helper()
	dir := filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	err := w.v.c.Tx(func(tx *store.Tx) error {
		for i := range n {
			local, path := fmt.Sprintf("local-%d", i), ""
			if i%2 == 0 { // of the others no hook named one
				path = filepath.Join(dir, local+".jsonl")
			}
			if s := text(i, local); s != "" {
				if err := os.WriteFile(filepath.Join(dir, local+".jsonl"), []byte(s), 0o600); err != nil {
					return err
				}
			}
			state := []string{"ended", "archived", "folder_removed"}[i%3]
			if _, err := tx.Exec(`INSERT INTO sessions (id, local_id, folder, kind, state, activity, transcript, created, updated, ended)
				VALUES (?, ?, 'web', 'service', ?, 'idle', ?, ?, 1, 1)`, fmt.Sprintf("cse_%d", i), local, state, path, i); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
}

// known counts the recorded sessions whose account is known.
func (w *world) known() (n int) {
	w.t.Helper()
	if err := w.v.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM sessions WHERE organization <> ''`).Scan(&n)
	}); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestTheSessionsOfAnEarlierVersionGetTheirAccountAtTheFirstStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.earlier(8, func(i int, local string) string {
		return []string{ownerLine(local, "acme") + "\n" + userLine + "\n", ownerLine(local, "other") + "\n",
			"", "", // gone
			userLine + "\n", ownerLine("local-0", "other") + "\n", // none of its own
			ownerLine(local, "acme")[:50], ownerLine(local, "acme")}[i] // cut
	})
	w.Restart()
	for i, want := range []string{"acme", "other", "", "", "", "", "", ""} {
		w.wantOwner("at the first start", fmt.Sprintf("cse_%d", i), want)
	}
	var updated int
	if err := w.v.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM sessions WHERE updated = 1`).Scan(&updated)
	}); err != nil || updated != 8 {
		t.Errorf("%d rows as they were updated last, %v", updated, err)
	}

	// Whose they are is in no answer and in no log.
	told, err := json.Marshal([]any{w.list(true), w.query(sessions.ListArgs{AddressOrID: "cse_0"}), w.Events(true)})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range w.Logs.Find("", "", "", "") {
		told = fmt.Append(told, r.Msg, r.Attrs)
	}
	if !strings.Contains(string(told), "cse_0") || !strings.Contains(string(told), "were read") {
		t.Fatal("nothing was looked at")
	}
	told = bytes.ReplaceAll(told, []byte("of_other_accounts"), nil) // a field's name
	for _, name := range []string{"acme", "other", claudecli.HashID("acme")[:8], claudecli.HashID("other")[:8]} {
		if strings.Contains(string(told), name) {
			t.Errorf("%s is told", name)
		}
	}
}

// sweep is the first sweep a day later.
func (w *world) sweep() {
	w.t.Helper()
	w.Clock.Advance(24 * time.Hour)
	w.v.c.Notify(core.NotifySweep, core.Sweep{At: w.Clock.Now()})
	w.Settle()
}

func TestSessionsOfNoKnownAccountAreReadAgainInTheSweepAndWhenAnotherAccountIsInUse(t *testing.T) {
	t.Parallel()
	takes := time.Duration(0)
	w := newWorldOn(t, coretest.Options{WorkerTakes: func(string) time.Duration { return takes }}, "2.1.350", "", nil, nil)
	w.inUse("acme")
	w.earlier(2, func(int, string) string { return "" })
	tr := w.transcript("local-a", titleLine("web/1"))
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": tr, "session_id": "local-a"})
	dir := filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web")
	write := func(local string) {
		if err := os.WriteFile(filepath.Join(dir, local+".jsonl"), []byte(ownerLine(local, "acme")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("local-0")
	w.Settle()
	w.v.c.Notify(core.NotifySweep, core.Sweep{At: w.Clock.Now()})
	w.Settle()
	w.wantOwner("in a sweep within the day", "cse_0", "")
	w.sweep()
	w.wantOwner("in the next day's", "cse_0", "acme")

	write("local-1")
	appendLines(t, tr, ownerLine("local-a", "acme"))
	w.inUse("acme")
	w.Settle()
	w.wantOwner("the same account again", "cse_1", "")
	// The active session's is known at once, that of the others when the worker has ended.
	takes = time.Second
	w.inUse("other")
	w.Settle()
	w.Signal("web", "cse_a", "Notification", map[string]string{"transcript_path": tr})
	w.wantOwner("another account in use", "cse_a", "acme")
	w.wantOwner("another account in use", "cse_1", "")
	w.Advance(time.Second)
	w.wantOwner("a second later", "cse_1", "acme")

	// What a worker found of an active session is not lost when that is saved next.
	takes = 0
	b := w.transcript("local-b", titleLine("web/2"))
	w.Signal("web", "cse_b", "SessionStart", map[string]string{"transcript_path": b, "session_id": "local-b"})
	appendLines(t, b, ownerLine("local-b", "other"))
	w.sweep()
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	w.Signal("web", "cse_b", "Stop", map[string]string{"transcript_path": b})
	w.wantOwner("saved after the sweep", "cse_b", "other")
}

func TestThousandsOfSessionsAreReadInPartsAndAWardenThatEndsGoesOnWhereItWas(t *testing.T) {
	t.Parallel()
	const all = 1500
	workers := 0.0
	w := newWorldOn(t, coretest.Options{WorkerTakes: func(name string) time.Duration {
		if name == "sessions.sessions.owners" {
			workers += 0.5 // asked twice for each
			return time.Second
		}
		return 0
	}}, "2.1.350", "", nil, nil)
	w.earlier(all, func(_ int, local string) string { return ownerLine(local, "acme") + "\n" })
	w.Restart()
	if n := w.known(); n != 0 {
		t.Fatalf("%d known before a worker ended", n)
	}
	w.list(true) // the loop answers meanwhile
	w.Advance(3 * time.Second)
	if n := w.known(); n != 600 {
		t.Errorf("%d known after three parts, want 600", n)
	}
	w.wantOwner("the newest first", fmt.Sprintf("cse_%d", all-1), "acme")
	w.wantOwner("the oldest last", "cse_0", "")
	workers = 0
	w.Restart()
	if n := w.known(); n != 600 {
		t.Errorf("%d known after the warden ended", n)
	}
	w.Advance(time.Minute)
	if n := w.known(); n != all {
		t.Errorf("%d known in the end", n)
	}
	if workers != 5 {
		t.Errorf("%g parts for the 900 that were left, want 5", workers)
	}
}

func TestAChangeOfTheAccountWhileTheTranscriptsAreReadHasThemReadOnceMore(t *testing.T) {
	t.Parallel()
	w := newWorldOn(t, coretest.Options{WorkerTakes: func(name string) time.Duration {
		if name == "sessions.sessions.owners" {
			return time.Second
		}
		return 0
	}}, "2.1.350", "", nil, nil)
	w.earlier(250, func(i int, local string) string {
		if i == 249 {
			return ""
		}
		return ownerLine(local, "acme") + "\n"
	})
	w.Restart()
	w.inUse("acme")
	w.Advance(1500 * time.Millisecond) // the newest, whose transcript is not there, was looked at
	if err := os.WriteFile(filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web", "local-249.jsonl"),
		[]byte(ownerLine("local-249", "acme")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.inUse("other")
	w.Advance(500 * time.Millisecond)
	if n := w.known(); n != 249 {
		t.Errorf("%d known after the first reading", n)
	}
	w.Advance(time.Second)
	if n := w.known(); n != 250 {
		t.Errorf("%d known after the second", n)
	}
}

// A session that ended is saved once more when it proves to be archived, from what was
// known of it at its end.
func TestTheAccountFoundAfterASessionsEndStays(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	dir := w.Layout.ServiceLogs("folder", "web")
	w.sessionProc(501, "cse_a", w.Clock.Now())
	tr := w.transcript("local-a", titleLine("web/1"))
	p := map[string]string{"transcript_path": tr, "session_id": "local-a", "reason": "other"}
	w.Signal("web", "cse_a", "SessionStart", p)
	w.Advance(10 * time.Second)
	w.Signal("web", "cse_a", "SessionEnd", p)
	appendLines(t, tr, ownerLine("local-a", "acme"))
	// Read again for another account in use.
	w.inUse("acme")
	w.Settle()
	w.inUse("other")
	w.Settle()
	w.wantOwner("after its end", "cse_a", "acme")
	w.inUse("acme")
	w.appendLog(filepath.Join(dir, "debug-cse_a.log"), "[DEBUG] [print.ts] end_session received, reason=archived")
	w.proc.Remove(501)
	w.Advance(20 * time.Second)
	if e := w.entry("cse_a"); e.State != "archived" {
		t.Fatalf("it is %s", e.State)
	}
	w.wantOwner("archived", "cse_a", "acme")
}

func TestTheFirstAccountThatIsKnownHasNothingReadAgain(t *testing.T) {
	t.Parallel()
	workers := 0
	w := newWorldOn(t, coretest.Options{WorkerTakes: func(name string) time.Duration {
		if name == "sessions.sessions.owners" {
			workers++
		}
		return 0
	}}, "2.1.350", "", nil, nil)
	w.earlier(1, func(int, string) string { return "" })
	w.Restart()
	at := workers
	w.inUse("acme")
	w.Settle()
	if at == 0 || workers != at {
		t.Errorf("asked %d times at the start, %d with the first account", at, workers)
	}
	w.inUse("other")
	w.Settle()
	if workers == at {
		t.Error("nothing was read for another account")
	}
}
