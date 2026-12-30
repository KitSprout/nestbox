package reports_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/reportdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
)

var ship = ipc.Extension("ship")

// channelled is a world with the module extensions itself and the extension ship, whose
// service takes the report on its channel; run is a program for it beside.
func channelled(t *testing.T, run string, off bool) *world {
	t.Helper()
	w := &world{t: t, given: map[string][]reportdoc.Report{}, orgs: map[string]string{"org-w": "work"},
		ends: func(string) extform.Outcome { return extform.Outcome{End: extform.Done} }}
	w.Harness = coretest.New(t, coretest.Options{Folders: []string{"web"}, HostClock: true}, w, coretest.Extensions(), &fresh{w})
	w.Settle()
	dir := filepath.Join(w.Layout.Home, "ship")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(`{"interface": 2, "name": "ship", "version": "1.0.0", "brief": "b",
		"service": {"run": ["sh"], "channel": "stdio"}, "report": {"every": "1h", "timeout": "90s"`+run+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := coretest.SaveExtension(w.Layout, "ship", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}, ServiceAsked: true, ServiceOff: off,
		Report: &manifest.ReportChoice{On: true, Every: time.Hour}}); err != nil {
		t.Fatal(err)
	}
	w.changed("ship")
	return w
}

// told are the envelopes of the type kind that the service was given.
func (w *world) told(kind string) (out []envelope.Envelope) {
	for _, m := range w.Keeper.Sent(ipc.TypeChannelIn) {
		if e, refused := envelope.DecodeOwn([]byte(m.Line)); refused == nil && e.Type == kind {
			out = append(out, e)
		}
	}
	return out
}

func (w *world) writes(e envelope.Envelope) {
	w.t.Helper()
	line, err := envelope.Encode(e)
	if err != nil {
		w.t.Fatal(err)
	}
	w.Keeper.Wrote(ship, string(line))
	w.Settle()
}

func (w *world) opens() {
	hellos := w.told("hello")
	w.writes(envelope.Envelope{Type: "hello", ID: hellos[len(hellos)-1].ID, Body: &envelope.Hello{}})
}

func (w *world) acks(outcome, reason string) {
	given := w.told("report")
	w.writes(envelope.Envelope{Type: "ack", ID: given[len(given)-1].ID, Body: &envelope.Ack{Outcome: outcome, Reason: reason}})
}

func TestAReportGoesOverTheChannelOnceThatIsOpenAndIsAcknowledgedThere(t *testing.T) {
	t.Parallel()
	w := channelled(t, "", false)
	if n := len(w.told("report")); n != 0 || w.note("ship").Reason != "" {
		t.Fatalf("before the hello was answered: %d given, %q", n, w.note("ship").Reason)
	}
	w.Advance(30 * time.Second)
	if why := w.note("ship").Reason; why != "its background service does not run" && why != "its background service has not opened its channel" {
		t.Fatalf("after its time: %q", why)
	}
	w.opens()
	given := w.told("report")
	if len(given) != 1 || given[0].Body.(*envelope.Report).Accounts.State != "ok" || w.note("ship").LastAt != nil {
		t.Fatalf("once it is open: %d given", len(given))
	}
	w.acks("done", "")
	if n := w.note("ship"); n.LastAt == nil || n.Reason != "" || w.state("ship") != "ok " {
		t.Fatalf("taken: %+v", n)
	}
	w.Advance(time.Hour)
	w.acks("later", "the server is away")
	if len(w.told("report")) != 2 || !strings.HasPrefix(w.state("ship"), "problem its report was not taken: the server is away") {
		t.Fatalf("not now: %d given, %s", len(w.told("report")), w.state("ship"))
	}
	w.Advance(time.Minute)
	again := w.told("report")
	if len(again) != 3 || again[2].ID == again[1].ID {
		t.Fatalf("tried again: %d given", len(again))
	}
	// Nothing said within its time.
	w.Advance(90 * time.Second)
	if !strings.Contains(w.state("ship"), "its background service did not say what became of it within 1m30s") {
		t.Errorf("not acknowledged: %s", w.state("ship"))
	}
	w.writes(envelope.Envelope{Type: "ack", ID: again[2].ID, Body: &envelope.Ack{Outcome: "done"}}) // too late: another follows
	if w.state("ship") == "ok " {
		t.Error("a word that came too late counts")
	}
	if len(w.given["ship"]) != 0 {
		t.Error("its program was run too")
	}
}

func TestAReportThatIsWithAServiceThatEndsIsGivenToTheNextRun(t *testing.T) {
	t.Parallel()
	w := channelled(t, "", false)
	w.opens()
	w.Keeper.ExitOf(ship, 1)
	w.Settle()
	if !strings.Contains(w.state("ship"), "its background service ended without saying what became of it") {
		t.Errorf("ended: %s", w.state("ship"))
	}
	w.opens()
	if n := len(w.told("report")); n != 2 {
		t.Fatalf("the next run was given %d in all", n)
	}
	// The warden is another: it does not know of the one that is out, and gives a new one.
	old := w.told("report")[1].ID
	w.Restart()
	w.Settle()
	w.writes(envelope.Envelope{Type: "ack", ID: old, Body: &envelope.Ack{Outcome: "done"}})
	if w.note("ship").LastAt != nil {
		t.Error("a word on a report of the warden before counts")
	}
	w.opens()
	w.acks("done", "")
	if n := len(w.told("report")); n != 3 || w.state("ship") != "ok " {
		t.Errorf("%d given, %s", n, w.state("ship"))
	}
	// What was given and not recorded as taken comes again, and nothing is left out.
	w.Advance(time.Hour)
	w.Restart()
	w.Settle()
	w.Advance(time.Hour)
	w.opens()
	var given []*envelope.Report
	for _, e := range w.told("report") {
		given = append(given, e.Body.(*envelope.Report))
	}
	if len(given) != 5 {
		t.Fatalf("%d given", len(given))
	}
	lost, next := given[3], given[4]
	if had := lost.Tokens.Rows; lost.Since == given[2].Since || next.Since != lost.Since || next.Until == lost.Until || len(had) == 0 || len(next.Tokens.Rows) <= len(had) || !reflect.DeepEqual(next.Tokens.Rows[:len(had)], had) {
		t.Errorf("before the stop %s to %s with %+v, after it %s to %s with %+v", lost.Since, lost.Until, had, next.Since, next.Until, next.Tokens.Rows)
	}
}

func TestWhileTheServiceIsOffItsProgramTakesTheReportWhereThereIsOne(t *testing.T) {
	t.Parallel()
	w := channelled(t, `, "run": ["sh"]`, true)
	if len(w.given["ship"]) != 1 || len(w.told("report")) != 0 || w.state("ship") != "ok " {
		t.Errorf("off: %d runs, %d lines, %s", len(w.given["ship"]), len(w.told("report")), w.state("ship"))
	}
	w = channelled(t, `, "run": ["sh"]`, false)
	w.opens()
	if len(w.given["ship"]) != 0 || len(w.told("report")) != 1 {
		t.Errorf("on: %d runs, %d lines", len(w.given["ship"]), len(w.told("report")))
	}
}

// Added, the first report goes as soon as the service opens its channel, and none is told
// to have failed before.
func TestTheFirstReportWaitsForTheChannelToOpen(t *testing.T) {
	t.Parallel()
	w := channelled(t, "", false)
	w.Advance(5 * time.Second)
	w.opens()
	w.acks("done", "")
	if n := len(w.told("report")); n != 1 || w.state("ship") != "ok " || w.note("ship").LastAt == nil {
		t.Errorf("%d given, %s", n, w.state("ship"))
	}
}

// One that was refused right after the opening waits as any other, and one that is due while
// the service is being stopped is not given to it.
func TestAReportNotTakenAtTheOpeningWaitsItsTime(t *testing.T) {
	t.Parallel()
	w := channelled(t, "", false)
	hello := w.told("hello")[0].ID
	line, _ := envelope.Encode(envelope.Envelope{Type: "hello", ID: hello, Body: &envelope.Hello{}})
	w.Keeper.Wrote(ship, string(line))
	w.Settle()
	w.acks("later", "not yet")
	if n := len(w.told("report")); n != 1 {
		t.Fatalf("%d given at once", n)
	}
	w.Advance(time.Minute)
	if n := len(w.told("report")); n != 2 {
		t.Errorf("%d given after a minute", n)
	}
	w.Keeper.Lingers = true
	w.Keeper.Report(ipc.ServiceProc{Service: ship, State: ipc.StateStopped, Asked: true})
	w.Settle()
	if why := w.state("ship"); !strings.Contains(why, "its background service was stopped") {
		t.Errorf("stopped with a report: %s", why)
	}
}
