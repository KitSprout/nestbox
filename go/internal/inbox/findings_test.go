package inbox_test

import (
	"testing"
	"time"

	"nestbox/internal/core/records"
)

// The hook of a session that is open again waits some milliseconds before Claude Code's own
// record says that it is idle: what waited for it comes in once that says so, and not after
// the time for which a session at work is left alone.
func TestWhatWaitedComesInOnceTheRecordSaysThatItsSessionIsIdle(t *testing.T) {
	t.Parallel()
	w := lineWorld(t, automatic)
	w.stop("n1")
	w.h.Advance(time.Minute)
	w.mustSend("w1", "n1", "the build is red")
	w.h.Advance(5 * time.Minute)
	w.wantWakes(0, 0, "while it is not open")
	w.status["n1"] = ""
	w.talks["n1"] = records.Talk{Signalled: w.h.Clock.Now()}
	w.resume("n1")
	w.waits("notes", "n1", 702, 70)
	w.h.Advance(10 * time.Millisecond)
	w.wantWakes(0, 0, "before its record says so")
	w.status["n1"] = "idle"
	w.h.Advance(2 * time.Second)
	w.wantWakes(1, 0, "once it does")

	// One that goes on being in another state is looked at seldom.
	w = lineWorld(t, automatic)
	w.waits("notes", "n1", 701, 70)
	w.status["n1"] = ""
	w.talks["n1"] = records.Talk{Signalled: w.h.Clock.Now()}
	was := w.reads
	w.mustSend("w1", "n1", "x")
	w.h.Advance(time.Hour)
	if n := w.reads - was; n > 90 {
		t.Errorf("Claude Code's record was read %d times in an hour", n)
	}
}

// The sender of a message is told of its answer by what holds for its own session, though no
// message and no item names that yet.
func TestTheSenderIsToldOfItsAnswerByWhatItsOwnSessionTakes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, opt{settings: "defaults.deliver = [{way = \"automatic\"}]\n"})
	w.open("a", "notes", "1")
	w.open("b", "web", "1")
	w.closed["notes"] = true // it takes no line, but a hook waits there
	w.waits("notes", "a", 701, 70)
	w.h.Advance(2 * time.Minute)
	text, err := w.send2("notes", "a", "web/1", "which one?")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "An answer comes in here as soon as this session can take it.")
}
