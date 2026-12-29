package coretest_test

import (
	"testing"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
)

// These are the core's contract tests: a feature module written against
// the Core and Decl interfaces, driven through the harness the way later
// modules are tested.

var codeSample = events.Define("sample_down", events.Action, events.Doc("A sample matter for the contract tests."))

type sample struct {
	c      core.Core
	checks int
}

func (s *sample) Name() string { return "sample" }
func (s *sample) Declare(d *decl.Decl) {
	d.Code(codeSample)
	d.Op(decl.Op{Name: "sample_restart", Kind: decl.Action, Args: struct{}{}, Reply: struct{}{},
		Doc: "Restart the sample folder when idle."})
}
func (s *sample) Start(c core.Core) error {
	s.c = c
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) { d.Exe = "/c/claude" }))
	c.Handle("sample_restart", func(call *core.Call) {
		c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "requested"})
		call.Reply(struct{}{})
	})
	var check func()
	check = func() {
		s.checks++
		if srv, ok := c.Facts().Service(ipc.Folder("web")); ok && srv.State == ipc.StateStopped {
			c.Emit(codeSample, events.Occurrence{Folder: "web", What: "web is stopped"})
		} else {
			c.Resolve(codeSample, "web", "")
		}
		c.At(c.Now().Add(30*time.Second), core.Judge, "check", check)
	}
	c.At(c.Now(), core.Judge, "check", check)
	return nil
}

func TestTheHarnessRunsAModuleAgainstTheFakeKeeperAndClock(t *testing.T) {
	s := &sample{}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, s)
	if s.checks != 1 {
		t.Fatalf("the timer due at start ran %d times", s.checks)
	}
	if srv := h.Keeper.Services(); len(srv) != 2 || srv[1].State != ipc.StateRunning {
		t.Fatalf("services %+v", srv)
	}
	h.Advance(5 * time.Minute)
	if s.checks != 11 {
		t.Fatalf("%d checks in five minutes", s.checks)
	}
	h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	h.Advance(30 * time.Second)
	if ev := h.EventsOf("sample_down"); len(ev) != 1 || ev[0].State != "open" {
		t.Fatalf("events %+v", ev)
	}
	sessions := s.c // the sample stands in for the busy source too
	sessions.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	if r := h.Call(coretest.Terminal(), true, "sample_restart", nil); !r.OK {
		t.Fatalf("%+v", r)
	}
	if _, ok := h.Keeper.Last(ipc.TypeRestart); ok {
		t.Fatal("restarted while busy")
	}
	h.Restart()
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if m, ok := h.Keeper.Last(ipc.TypeRestart); !ok || m.Name != "web" {
		t.Fatal("the waiting restart was lost over the warden restart")
	}
	h.Advance(30 * time.Second)
	if ev := h.EventsOf("sample_down"); ev[0].State == "open" {
		t.Fatal("still open after the restart")
	}
}

func TestTheFakeKeeperKeepsItsStateAndAnswersLikeTheKeeper(t *testing.T) {
	h := coretest.New(t, coretest.Options{Folders: []string{}}, &sample{})
	if _, ok := h.Keeper.Last(ipc.TypeHello); !ok {
		t.Fatal("no hello")
	}
	specs, _, _ := h.Keeper.State()
	if _, ok := specs[ipc.Folder("entry")]; !ok {
		t.Fatalf("specs %v", specs)
	}
	h.Advance(30 * time.Second)
	if _, ok := h.Keeper.Last(ipc.TypeHealth); !ok {
		t.Fatal("no health check")
	}
	if k := h.W.Facts().Keeper(); k.State != facts.KeeperRunning {
		t.Fatalf("keeper %+v", k)
	}
}

func TestTheFakeClaudeAndProcAnswerFromTheirFields(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true})
	v, err := h.Claude.Version(t.Context())
	if err != nil || v.String() != "2.1.350" {
		t.Fatalf("%v %v", v, err)
	}
	h.Claude.SetVersion("2.1.351")
	if err := claudecheck.Verify(t.Context(), h.Claude, v, nil); err == nil {
		t.Fatal("verified the wrong version")
	}
	h.Proc.Signal(9, 15)
	if s := h.Proc.Signals(); len(s) != 1 || s[0].PID != 9 {
		t.Fatalf("%+v", s)
	}
}

func TestTheFakeKeeperAnswersOutputWithWhereEachRunBegins(t *testing.T) {
	k := coretest.NewFakeKeeper(t)
	rec := &outputRecorder{}
	k.Attach(rec)
	if err := k.Send(ipc.Message{Type: ipc.TypeSetState, Specs: []ipc.LaunchSpec{{Service: ipc.Folder("a"), Exe: "/x"}}}); err != nil {
		t.Fatal(err)
	}
	k.Output("a", "first run\n", "")
	first := k.PID("a")
	k.Exit("a", 1)
	k.Output("a", "second run\n", "oops\n")
	if err := k.Send(ipc.Message{Type: ipc.TypeGetOutput, ID: "o1", Service: ipc.Folder("a")}); err != nil {
		t.Fatal(err)
	}
	var out *ipc.Message
	for i := range rec.got {
		if rec.got[i].Type == ipc.TypeOutput {
			out = &rec.got[i]
		}
	}
	if out == nil || out.ID != "o1" || string(out.Stdout) != "first run\nsecond run\n" || string(out.Stderr) != "oops\n" {
		t.Fatalf("output %+v", out)
	}
	if len(out.Runs) != 2 || out.Runs[0].PID != first || out.Runs[1].PID != k.PID("a") || out.Runs[1].Stdout != 10 {
		t.Fatalf("runs %+v", out.Runs)
	}
}

type outputRecorder struct{ got []ipc.Message }

func (r *outputRecorder) KeeperMessage(m ipc.Message) { r.got = append(r.got, m) }

// receiver keeps what the keeper says.
type receiver []ipc.Message

func (r *receiver) KeeperMessage(m ipc.Message) { *r = append(*r, m) }

// Health checks that are the same are read once; whatever differs from the one before, in
// the check or in its answer, is passed on as it is, and each keeps its own ids.
func TestAHealthCheckThatDiffersIsPassedOnAsItIs(t *testing.T) {
	k := coretest.NewFakeKeeper(t)
	var got receiver
	k.Attach(&got)
	ask := func(m ipc.Message) (sent, answer ipc.Message) {
		t.Helper()
		m.Type, m.V = ipc.TypeHealth, ipc.ProtocolVersion
		if err := k.Send(m); err != nil {
			t.Fatal(err)
		}
		sent, _ = k.Last(ipc.TypeHealth)
		return sent, got[len(got)-1]
	}
	for _, id := range []string{"a", "b", "c"} {
		if sent, answer := ask(ipc.Message{ID: id, CID: "of " + id}); sent.ID != id || answer.Type != ipc.TypeHealthReply || answer.ID != id || answer.CID != "of "+id || len(answer.Services) != 0 {
			t.Errorf("%s: %+v, answered %+v", id, sent, answer)
		}
	}
	if sent, _ := ask(ipc.Message{ID: "d", Mode: ipc.StopNow}); sent.Mode != ipc.StopNow {
		t.Errorf("what the check says is lost: %+v", sent)
	}
	if sent, _ := ask(ipc.Message{ID: "e"}); sent.Mode != "" {
		t.Errorf("the next one has it still: %+v", sent)
	}
	k.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 7})
	_, answer := ask(ipc.Message{ID: "f"})
	if len(answer.Services) != 1 || answer.Services[0].PID != 7 {
		t.Fatalf("a service that runs since: %+v", answer)
	}
	answer.Services[0].PID = 8 // of whoever got it
	if _, answer = ask(ipc.Message{ID: "g"}); answer.Services[0].PID != 7 {
		t.Errorf("what one reader changed reaches the next: %+v", answer)
	}
	k.Version = "2.0.0"
	if _, answer = ask(ipc.Message{ID: "h"}); answer.Version != "2.0.0" {
		t.Errorf("another version: %+v", answer)
	}
}
