package extensions_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/coretest"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

// checked is an extension of interface 2 with a health check, whose script says what the
// file said has and counts its runs; it waits while the file hold is there.
func (w *world) checked(rec extform.Record) {
	w.t.Helper()
	w.path = "/usr/bin:/bin"
	w.environ()
	dir := filepath.Join(w.Layout.Home, "pinger")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	for name, text := range map[string]string{
		manifest.File: `{"interface": 2, "name": "pinger", "version": "1.0.0", "brief": "b", "settings": [{"key": "server", "ask": "Server", "default": "one"}],
			"commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}], "health": {"run": ["sh", "./health.sh"], "timeout": "20s"}}`,
		"health.sh": `echo run >> "$NESTBOX_EXT_DIR/runs"
while [ -e "$NESTBOX_EXT_DIR/hold" ]; do sleep 0.02; done
. "$NESTBOX_EXT_DIR/said"
`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
	rec.Source = extform.Source{Kind: extform.FromFolder, Address: dir}
	if err := coretest.SaveExtension(w.Layout, "pinger", rec); err != nil {
		w.t.Fatal(err)
	}
	w.changed()
}

func (w *world) file(name string) string { return filepath.Join(w.Layout.Home, "pinger", name) }

func (w *world) will(script string) {
	w.t.Helper()
	if err := os.WriteFile(w.file("said"), []byte(script), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) runs() int {
	b, _ := os.ReadFile(w.file("runs"))
	return strings.Count(string(b), "run\n")
}

func (w *world) looked() extform.Listed {
	w.t.Helper()
	var l extform.Listing
	w.Decode(w.Call(coretest.Terminal(), true, extform.OpList, extform.ListArgs{Extension: "pinger", Look: true}), &l)
	if len(l.Rows) != 1 {
		w.t.Fatalf("pinger is not listed: %+v", l)
	}
	return l.Rows[0]
}

const good = `echo '{"state": "ok", "message": "connected"}'`

func TestAHealthCheckRunsWhenItIsLookedAtAndNotOtherwise(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.checked(extform.Record{})
	w.will(good)
	w.Advance(time.Hour)
	if e := w.listed(); w.runs() != 0 || e.Health != nil || e.Choices.Health.Every != "look" {
		t.Fatalf("while nobody looks it ran %d times: %+v", w.runs(), e.Health)
	}
	at := w.Clock.Now()
	if e := w.looked(); w.runs() != 1 || e.State != "ok" || e.Health == nil || e.Health.State != "ok" || e.Health.Message != "connected" || !e.Health.At.Equal(at) {
		t.Fatalf("looked at: %d runs, %+v", w.runs(), e.Health)
	}
	w.will(`echo '{"state": "problem", "message": "the share is asleep"}'`)
	w.Advance(59 * time.Second)
	if e := w.looked(); w.runs() != 1 || e.State != "ok" || !e.Health.At.Equal(at) {
		t.Errorf("again within a minute: %d runs, %+v", w.runs(), e.Health)
	}
	w.Restart() // what it said is kept, with its time
	w.Settle()
	if e := w.listed(); e.Health == nil || !e.Health.At.Equal(at) {
		t.Errorf("after a new warden: %+v", e.Health)
	}
	w.Advance(time.Second)
	if e := w.looked(); w.runs() != 2 || e.State != "problem" || e.Reason != "the share is asleep" {
		t.Errorf("after a minute: %d runs, %s %q", w.runs(), e.State, e.Reason)
	}
	if e := w.listed(); e.State != "problem" { // it holds up nothing
		t.Errorf("listed as %s", e.State)
	}
}

func TestWhatAHealthCheckDoesInPlaceOfAnAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for script, want := range map[string]string{
		`exit 0`: "its health check gave no answer that can be read",
		`echo '{"state": "fine", "message": "x"}'`:                      "its health check gave no answer that can be read",
		`echo no such host >&2; exit 6`:                                 "its health check failed: no such host",
		`echo '{"state": "problem", "message": "signed out"}'; exit 1`:  "signed out",
		`printf '{"state": "problem", "message": "a\\u001b[31mb\\nc"}'`: "a [31mb",
		`echo '{"state": "problem", "message": ""}'`:                    "it says that it does not work",
	} {
		w.checked(extform.Record{})
		w.will(script)
		if e := w.looked(); e.State != "problem" || e.Reason != want {
			t.Errorf("%s: %s %q, want %q", script, e.State, e.Reason, want)
		}
	}
}

func TestAHealthCheckRunsAtItsIntervalCountedFromItsLastAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.checked(extform.Record{HealthEvery: 10 * time.Minute})
	if e := w.listed(); w.runs() != 1 || e.State != "problem" {
		t.Fatalf("at its start it ran %d times: %s", w.runs(), e.State)
	}
	w.will(good)
	w.Advance(6 * time.Minute)
	if e := w.looked(); w.runs() != 1 || e.State != "problem" { // a look shows the last answer alone
		t.Errorf("looked at: %d runs, %s", w.runs(), e.State)
	}
	w.Restart()
	w.Settle()
	w.Advance(4*time.Minute - time.Second)
	if w.runs() != 1 {
		t.Errorf("before the interval was over it ran %d times", w.runs())
	}
	w.Advance(time.Second)
	if e := w.listed(); w.runs() != 2 || e.State != "ok" || e.Choices.Health.Every != "10m" {
		t.Errorf("after it: %d runs, %s", w.runs(), e.State)
	}
	w.Advance(30 * time.Minute)
	if w.runs() != 5 {
		t.Errorf("after half an hour more: %d runs", w.runs())
	}
	w.checked(extform.Record{HealthEvery: 10 * time.Minute}) // a change of it
	if w.runs() != 6 {
		t.Errorf("after a change: %d runs", w.runs())
	}
}

// asks has somebody look, and gives what was answered once it is.
func (w *world) asks() func() *extform.Listed {
	w.t.Helper()
	req, err := api.NewRequest(extform.OpList, "", extform.ListArgs{Extension: "pinger", Look: true})
	if err != nil {
		w.t.Fatal(err)
	}
	var got *extform.Listed
	w.W.Request(coretest.Terminal(), req, func(r api.Response) {
		var l extform.Listing
		w.Decode(r, &l)
		got = &l.Rows[0]
	})
	w.Settle()
	return func() *extform.Listed { return got }
}

const checking = "extensions.extensions.health" // the worker

func TestALookWaitsForACheckForSomeSecondsAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.checked(extform.Record{})
	w.will(good)
	w.takes = map[string]time.Duration{checking: 8 * time.Second}
	first := w.asks()
	w.Advance(2 * time.Second)
	second := w.asks() // joins the one that runs
	w.Advance(3*time.Second - time.Millisecond)
	if first() != nil || second() != nil {
		t.Fatal("answered before the check has")
	}
	w.Advance(time.Millisecond)
	if e := first(); e == nil || e.State != "ok" || e.Health == nil || e.Health.State != "checking" || e.Health.At != nil {
		t.Fatalf("after its time: %+v", e)
	}
	w.Advance(time.Second)
	if second() != nil {
		t.Error("the second look did not wait its own time")
	}
	w.Advance(2 * time.Second)
	at := w.Clock.Now()
	if e := second(); w.runs() != 1 || e == nil || e.Health.State != "ok" && e.Health.State != "checking" {
		t.Errorf("%d runs, %+v", w.runs(), e)
	}
	if e := w.listed(); e.Health.State != "ok" {
		t.Fatalf("once it has: %+v", e.Health)
	}
	// Later the last answer is shown, with its own time.
	w.Advance(time.Hour)
	third := w.asks()
	w.Advance(5 * time.Second)
	if e := third(); e == nil || e.Health.State != "ok" || !e.Health.At.Equal(at) {
		t.Errorf("an hour later: %+v, said at %s", e.Health, at)
	}
}

// What a check says of the extension as it was before a change says nothing of it now.
func TestACheckThatRanDuringAChangeIsRunAnewForWhoWaits(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.checked(extform.Record{})
	w.will(`echo "{\"state\": \"problem\", \"message\": \"$NESTBOX_EXT_SET_SERVER\"}"`)
	w.takes = map[string]time.Duration{checking: 2 * time.Second}
	asked := w.asks()
	w.checked(extform.Record{Settings: map[string]string{"server": "two"}})
	w.will(good)
	w.Advance(2 * time.Second)
	if e := asked(); e != nil {
		t.Fatalf("answered with %+v", e.Health)
	}
	w.Advance(2 * time.Second)
	if e := asked(); e == nil || e.State != "ok" || w.runs() != 2 {
		t.Errorf("%d runs, %+v", w.runs(), e)
	}
}

// A check that hangs is ended at its time, and by an update, which does not wait for it.
func TestACheckThatHangsIsEnded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.checked(extform.Record{})
	w.will(good)
	lay, x := w.Layout, w.of()
	for name, end := range map[string]func(stop func()){"no answer": func(func()) {}, "": func(stop func()) { stop() }} {
		if err := os.WriteFile(w.file("hold"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(w.file("runs")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		x.Manifest.Health.Timeout = 300 * time.Millisecond
		if name == "" {
			x.Manifest.Health.Timeout = time.Hour
		}
		ctx, stop := context.WithCancel(context.Background())
		go func() {
			for w.runs() == 0 {
				_ = clock.Sleep(ctx, clock.Real(), 5*time.Millisecond)
			}
			end(stop)
		}()
		said, ok := programs.Check(ctx, lay, x, clock.Real(), []string{"PATH=/usr/bin:/bin"})
		stop()
		if ok != (name != "") || said.Message != name || ok && said.State != "problem" {
			t.Errorf("%q: %+v, %v", name, said, ok)
		}
	}
}

// of is the extension as its files are.
func (w *world) of() *extform.Installed {
	w.t.Helper()
	x, err := coretest.OpenExtension(w.Layout, manifest.ThisHost("1.0.0"), "pinger")
	if err != nil {
		w.t.Fatal(err)
	}
	return x
}

func TestWhenACheckRunsIsChosenAndPutBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.checked(extform.Record{Allowed: map[string]extform.Allowed{}, Settings: map[string]string{}})
	w.will(good)
	for _, every := range []string{"30s", "often", ""} {
		if _, e := w.propose(extform.KindSet, `{"extension":"pinger","choices":{"health":{"every":"`+every+`"}}}`); e == nil {
			t.Errorf("%q is taken", every)
		}
	}
	p, e := w.propose(extform.KindSet, `{"extension":"pinger","choices":{"health":{"every":"10m"}}}`)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(p.Statement, "Change pinger: Checks that it works, from when it is looked at to every 10m.") {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	w.yes(p.ID)
	if e := w.listed(); w.runs() != 1 || e.Choices.Health.Every != "10m" {
		t.Errorf("%d runs, %+v", w.runs(), e.Choices.Health)
	}
	back, e := w.revert(p.ID)
	if e != nil {
		t.Fatal(e)
	}
	w.yes(back.ID)
	if e := w.listed(); e.Choices.Health.Every != "look" {
		t.Errorf("put back: %+v", e.Choices.Health)
	}
}

// A check that cannot run is tried again after a minute, not at once and not never.
func TestACheckAtAnIntervalThatCannotRunIsTriedAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.checked(extform.Record{HealthEvery: 10 * time.Minute})
	w.will(good)
	file := w.file(manifest.File)
	whole, _ := os.ReadFile(file)
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A program that the login shell's PATH lacks, and one that does not read.
	for _, text := range []string{strings.Replace(string(whole), `"brief": "b",`, `"brief": "b", "needs": {"programs": ["no-such-program"]},`, 1), "{"} {
		write(text)
		w.changed()
		n := w.runs()
		w.Advance(time.Hour)
		if w.runs() != n {
			t.Fatalf("it ran with %s", text)
		}
		write(string(whole))
		w.Advance(time.Minute + time.Second)
		if e := w.listed(); w.runs() != n+1 || e.State != "ok" {
			t.Errorf("repaired: %d runs more, %s %q", w.runs()-n, e.State, e.Reason)
		}
	}
}

// After the clock was put back the last answer is of a time to come: it is not taken as new.
func TestAnAnswerOfATimeToComeIsNoNewOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.checked(extform.Record{})
	w.will(good)
	w.looked()
	later := w.Clock.Now().Add(24 * time.Hour)
	if err := coretest.ChangeExtension(w.Layout, "pinger", func(r *extform.Row) { r.Says.Health.At = later }); err != nil {
		t.Fatal(err)
	}
	w.changed()
	if e := w.looked(); w.runs() != 2 || e.Health.At.After(w.Clock.Now()) {
		t.Errorf("%d runs, said at %s", w.runs(), e.Health.At)
	}
}
