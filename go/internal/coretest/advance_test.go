package coretest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/decl"
)

// pastTimer re-arms its timer at a time already past, as a judgement that
// cannot apply a timeout yet might.
type pastTimer struct{}

func (*pastTimer) Name() string       { return "pasttimer" }
func (*pastTimer) Declare(*decl.Decl) {}
func (p *pastTimer) Start(c core.Core) error {
	var again func()
	again = func() { c.At(c.Now().Add(-time.Second), core.Judge, "again", again) }
	c.At(c.Now().Add(time.Second), core.Judge, "again", again)
	return nil
}

// recorder takes a harness failure as a panic, so a test can look at it.
type recorder struct {
	testing.TB
	msg *string
}

func (r *recorder) Fatalf(format string, args ...any) {
	*r.msg = fmt.Sprintf(format, args...)
	panic("recorded")
}
func (r *recorder) Fatal(args ...any) { r.Fatalf("%s", fmt.Sprint(args...)) }

func TestATimerThatKeepsComingBackFailsInsteadOfHanging(t *testing.T) {
	var failed string
	h := New(t, Options{Folders: []string{"web"}}, &pastTimer{})
	h.T = &recorder{TB: t, msg: &failed}
	func() {
		defer func() { _ = recover() }()
		h.Advance(time.Hour)
	}()
	if !strings.Contains(failed, "never became quiet") {
		t.Fatalf("advancing past a timer that keeps coming back: %q", failed)
	}
}
