package reports_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
)

// says has the extension name say, by a request of its program, what became of the id.
func (w *world) says(name, id, outcome, reason string) (known bool) {
	return core.Extensions(w.c).(interface {
		Acknowledged(name, id string, said ack.Said) bool
	}).Acknowledged(name, id, ack.Said{Outcome: outcome, Reason: reason})
}

// enveloped has every extension given the report as one of interface 2, and keeps the
// envelopes. meanwhile is called while the program of the last one runs.
func (w *world) enveloped(meanwhile func(name, id string)) *[]envelope.Envelope {
	given := &[]envelope.Envelope{}
	w.read2 = func(name string, line []byte) {
		e, refused := envelope.Decode(line)
		if refused != nil || !strings.HasSuffix(string(line), "}\n") {
			w.t.Errorf("no envelope on a line: %v\n%s", refused, line)
		}
		*given = append(*given, e)
		if meanwhile != nil {
			meanwhile(name, e.ID)
		}
	}
	return given
}

func TestAReportOfInterface2IsAnEnvelopeAndEachHasAnIDOfItsOwn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	given := w.enveloped(nil)
	w.choose("ship", true, time.Hour)
	w.ends = away
	w.Advance(time.Hour)
	w.Advance(time.Minute)
	if len(*given) != 3 {
		t.Fatalf("%d given", len(*given))
	}
	ids := map[string]bool{}
	for _, e := range *given {
		ids[e.ID] = true
	}
	first := (*given)[0].Body.(*envelope.Report)
	if len(ids) != 3 || (*given)[0].Type != "report" || *first.Every != "1h" || first.Accounts.State != "ok" || first.Accounts.Rows[0].Account != "home" ||
		first.Usage.Rows[0].Login != "default" || first.Days.State != "off" || first.Host.Login.Login != "default" || first.Host.Login.Expires.Later != nil {
		t.Errorf("ids %v, the first %+v", ids, first)
	}
}

// Whatever carries the word, the same follows: here by a request while the program runs,
// whose end then says nothing more.
func TestWhatAnExtensionSaysOfAReportWhileItsProgramRunsCountsAndNotItsEnd(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		outcome, reason string
		ends            extension.Outcome
		state           string
		next            time.Duration // from the try on
	}{
		"done, and the program fails":  {"done", "", extension.Outcome{End: extension.Fault, Reason: "broken"}, "ok ", time.Hour},
		"later, and it ends with 0":    {"later", "the server is away", extension.Outcome{End: extension.Done}, "problem its report was not taken: the server is away", time.Minute},
		"failed, and it ends with 0":   {"failed", "no such page", extension.Outcome{End: extension.Done}, "problem its report was not taken: no such page", time.Minute},
		"nothing, and it ends with 0":  {"", "", extension.Outcome{End: extension.Done}, "ok ", time.Hour},
		"nothing, and it is timed out": {"", "", extension.Outcome{End: extension.Fault, Reason: "it did not end within 2m0s"}, "problem its report was not taken: it did not end within 2m0s", time.Minute},
	} {
		w := newWorld(t)
		w.enveloped(func(ext, id string) {
			if c.outcome != "" && !w.says(ext, id, c.outcome, c.reason) {
				t.Errorf("%s: not known", name)
			}
		})
		w.ends = func(string) extension.Outcome { return c.ends }
		w.choose("ship", true, time.Hour)
		if got := w.state("ship"); !strings.HasPrefix(got, c.state) || c.state == "ok " && got != c.state {
			t.Errorf("%s: %q, want %q", name, got, c.state)
		}
		if next := w.note("ship").NextAt; next == nil || !next.Equal(w.Clock.Now().Add(c.next)) {
			t.Errorf("%s: the next at %v, now %v", name, next, w.Clock.Now())
		}
	}
}

func TestAWordOnAReportCountsOnceForItsOwnExtensionAndWhileItWaitsForOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	word := ""
	given := w.enveloped(func(name, id string) {
		if w.says("other", id, "done", "") {
			t.Error("another extension spoke for it")
		}
		if word == "" {
			return
		}
		for i, outcome := range []string{word, word, "failed"} { // the answer to the first was lost
			if !w.says(name, id, outcome, "second thoughts") {
				t.Errorf("word %d: not known", i+1)
			}
		}
	})
	w.ends = away
	w.choose("ship", true, time.Hour)
	if w.says("ship", (*given)[0].ID, "done", "") || w.says("ship", "rep-nobody", "done", "") {
		t.Error("a word that came after the program had ended, or on none, is known")
	}
	if n := w.note("ship"); n.LastAt != nil {
		t.Errorf("it is taken: %+v", n)
	}
	word = "done"
	w.Advance(time.Minute)
	if len(*given) != 2 || w.state("ship") != "ok " || w.note("ship").LastAt == nil {
		t.Fatalf("%d given, %s", len(*given), w.state("ship"))
	}
	if last := (*given)[1].ID; !w.says("ship", last, "done", "") || !w.says("ship", last, "failed", "") {
		t.Error("the last word again is not known")
	}
	if w.state("ship") != "ok " {
		t.Errorf("a later word changed it: %s", w.state("ship"))
	}
}

func TestAReportAskedForIsAnsweredByItsWordAndMovesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	before := w.note("ship")
	w.enveloped(func(name, id string) { w.says(name, id, "later", "the server is away") })
	var tried extension.ReportTried
	w.Decode(w.Call(coretest.Terminal(), true, extension.OpReportSend, extension.ReportSendArgs{Extension: "ship"}), &tried)
	if after := w.note("ship"); tried.Taken || tried.Reason != "the server is away" || !after.NextAt.Equal(*before.NextAt) || w.state("ship") != "ok " {
		t.Errorf("%+v, before %+v, after %+v, %s", tried, before, after, w.state("ship"))
	}
}

// One asked for while the one by the interval is with the extension: each has its own end.
func TestAReportAskedForBesideTheOneByTheIntervalLeavesThatUnderWay(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.choose("ship", true, time.Hour)
	n := 0
	given := w.enveloped(func(name, id string) {
		if n++; n > 1 {
			return
		}
		w.Call(coretest.Terminal(), true, extension.OpReportSend, extension.ReportSendArgs{Extension: name})
		core.Extensions(w.c).Changed(name) // looks again, and must see the first still running
		w.says(name, id, "later", "not yet")
	})
	w.Advance(time.Hour)
	if len(*given) < 2 {
		t.Fatalf("%d given", len(*given))
	}
	byInterval := 0
	for _, e := range *given {
		if r := e.Body.(*envelope.Report); r.Until.Sub(r.Since.Time) <= time.Hour {
			byInterval++
		}
	}
	if byInterval != 2 { // the one under way, and after the change the next try
		t.Errorf("%d by the interval of %d", byInterval, len(*given))
	}
}

// A change of the extension while it has a report: the next try does not wait.
func TestAChangeWhileAProgramRunsHasTheNextTryAtOnceHoweverItWasSaid(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	n := 0
	given := w.enveloped(func(name, id string) {
		if n++; n > 1 {
			return
		}
		w.says(name, id, "later", "a wrong address")
		core.Extensions(w.c).Changed(name)
	})
	w.choose("ship", true, time.Hour)
	if len(*given) != 2 || w.state("ship") != "ok " {
		t.Errorf("%d given, %s", len(*given), w.state("ship"))
	}
}

// What nestbox report shows is what an extension of interface 2 is given, but for the head
// of the envelope; a reading of nobody's has no key, and is left out of both.
func TestTheReportShownHasTheFieldsOfTheEnvelope(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var line []byte
	w.read2 = func(_ string, b []byte) { line = b }
	w.choose("ship", true, time.Hour)
	var shown, given map[string]json.RawMessage
	w.Decode(w.Call(coretest.Terminal(), true, extension.OpReport, extension.ReportArgs{Since: "7d"}), &shown)
	if err := json.Unmarshal(line, &given); err != nil {
		t.Fatal(err)
	}
	if string(shown["schema"]) != "2" || string(shown["every"]) != "null" {
		t.Errorf("schema %s, every %s", shown["schema"], shown["every"])
	}
	delete(shown, "schema")
	for _, own := range []string{"protocol", "type", "id"} {
		delete(given, own)
	}
	for k := range shown {
		if k != "every" && string(shown[k]) != string(given[k]) {
			t.Errorf("%s: shown\n%s\ngiven\n%s", k, shown[k], given[k])
		}
	}
	if len(shown) != len(given) {
		t.Errorf("%d fields shown, %d given", len(shown), len(given))
	}
}
