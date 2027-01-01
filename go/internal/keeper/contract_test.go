package keeper

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// contractStep is one step of the script the fake keeper and the keeper both
// play: a message of the warden, or a new warden connecting (the keeper's
// hello, then the warden's).
type contractStep struct {
	msg     ipc.Message
	connect bool
}

// heard is what a keeper answered to one step: its replies in order, and the
// states each service went through.
type heard struct {
	replies []string
	states  map[string][]string
}

func (h heard) String() string {
	var b strings.Builder
	for _, r := range h.replies {
		fmt.Fprintf(&b, "  %s\n", r)
	}
	var fs []string
	for f := range h.states {
		fs = append(fs, f)
	}
	slices.Sort(fs)
	for _, f := range fs {
		fmt.Fprintf(&b, "  %s: %s\n", f, strings.Join(h.states[f], " "))
	}
	return b.String()
}

func (h heard) count() (replies int, states map[string]int) {
	states = map[string]int{}
	for f, s := range h.states {
		states[f] = len(s)
	}
	return len(h.replies), states
}

// add files one keeper message: a service state under its service, anything
// else as a reply in a form that leaves out what differs between two runs
// (pids, times).
func (h *heard) add(m ipc.Message) {
	if m.Type == ipc.TypeServiceState && m.Proc != nil {
		svc := m.Proc.Kind + " " + m.Proc.Name
		h.states[svc] = append(h.states[svc], m.Proc.State)
		return
	}
	line := m.Type
	if m.ID != "" {
		line += " id=" + m.ID
	}
	if m.CID != "" {
		line += " cid=" + m.CID
	}
	switch m.Type {
	case ipc.TypeAck:
		if m.OK {
			line += " ok"
		} else {
			line += " code=" + m.Code + " error=" + m.Error
		}
	case ipc.TypeHello, ipc.TypeHealthReply:
		var specs, services []string
		for _, s := range m.Specs {
			specs = append(specs, s.Kind+" "+s.Name+":"+s.SpecID[:8])
		}
		for _, s := range m.Services {
			services = append(services, s.Kind+" "+s.Name+":"+s.State)
		}
		line += fmt.Sprintf(" program=%s specs=%v services=%v known_good=%v", m.Program, specs, services,
			m.KnownGoodWarden != "")
	case ipc.TypeOutput:
		line += " service=" + m.Kind + " " + m.Name
	case ipc.TypePendingRecords:
		for _, r := range m.Records {
			line += " " + r.Kind
		}
	}
	h.replies = append(h.replies, line)
}

// recorder takes the fake keeper's messages.
type recorder struct {
	mu  sync.Mutex
	got heard
}

func (r *recorder) KeeperMessage(m ipc.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got.add(m)
}

func (r *recorder) take() heard {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.got
	r.got = heard{states: map[string][]string{}}
	return out
}

// The fake keeper the warden's tests run against answers one script of
// messages as the keeper does: the same replies, and the same states for each
// service. The script covers holds (one stops no running service, a
// restart of a held service leaves it held, the end of a hold starts it), a
// changed spec, messages about an unknown service, an extension with a folder's
// name, health, a second warden's hello, disabling and removing folders.
//
//gate:slow plays a script against real services
func TestTheFakeKeeperAnswersAScriptAsTheKeeperDoes(t *testing.T) {
	t.Parallel()
	a := shSpec("a", sleepy)
	a2 := shSpec("a", sleepy+" # v2")
	b := shSpec("b", sleepy)
	extA := a
	extA.Service = ipc.Extension("a")
	extA = extA.WithID()
	holdA := ipc.Hold{Service: ipc.Folder("a"), Module: "login", Reason: "login_invalid"}
	holdB := ipc.Hold{Service: ipc.Folder("b"), Module: "online", Reason: "remote_control_off"}
	script := []contractStep{
		{connect: true},
		{msg: ipc.Message{Type: ipc.TypeSetState, ID: "s1", CID: "c1", Specs: []ipc.LaunchSpec{a}}},
		{msg: ipc.Message{Type: ipc.TypeSetState, ID: "s2", Specs: []ipc.LaunchSpec{a}, Holds: []ipc.Hold{holdA}}},
		{msg: ipc.Message{Type: ipc.TypeRestart, ID: "r1", CID: "c2", Service: ipc.Folder("a")}},
		{msg: ipc.Message{Type: ipc.TypeSetState, ID: "s3", Specs: []ipc.LaunchSpec{a}}},
		{msg: ipc.Message{Type: ipc.TypeSetState, ID: "s4", Specs: []ipc.LaunchSpec{a2}}},
		{msg: ipc.Message{Type: ipc.TypeStop, ID: "x1", Service: ipc.Folder("b"), Mode: ipc.StopGraceful}},
		{msg: ipc.Message{Type: ipc.TypeGetOutput, ID: "o1", Service: ipc.Folder("b")}},
		{msg: ipc.Message{Type: ipc.TypeSetState, ID: "s5", Specs: []ipc.LaunchSpec{a2, b}, Holds: []ipc.Hold{holdB}}},
		{msg: ipc.Message{Type: ipc.TypeGetOutput, ID: "o2", Service: extA.Service}},
		{msg: ipc.Message{Type: ipc.TypeSetState, ID: "e1", Specs: []ipc.LaunchSpec{a2, b, extA}, Holds: []ipc.Hold{holdB}}},
		{msg: ipc.Message{Type: ipc.TypeGetOutput, ID: "o3", Service: extA.Service}},
		{msg: ipc.Message{Type: ipc.TypeStop, ID: "x2", Service: extA.Service, Mode: ipc.StopGraceful}},
		{msg: ipc.Message{Type: "set_moon_phase", ID: "m1"}},
		{msg: ipc.Message{Type: ipc.TypeHealth, ID: "h1", CID: "c3"}},
		{connect: true},
		{msg: ipc.Message{Type: ipc.TypeSetState, ID: "s6", Specs: []ipc.LaunchSpec{a2, b}, Disabled: []ipc.Service{ipc.Folder("a")},
			Holds: []ipc.Hold{holdB}}},
		{msg: ipc.Message{Type: ipc.TypeSetState, ID: "s7"}},
		{msg: ipc.Message{Type: ipc.TypeHealth, ID: "h2"}},
	}
	wardenHello := ipc.Message{Type: ipc.TypeHello, Versions: []int{ipc.ProtocolVersion}, Program: "warden", Version: "test"}

	fake := coretest.NewFakeKeeper(t)
	fake.Version = harnessVersion
	rec := &recorder{got: heard{states: map[string][]string{}}}
	var want []heard
	for _, st := range script {
		if st.connect {
			fake.Attach(rec)
			fake.Send(wardenHello)
		} else {
			fake.Send(st.msg)
		}
		want = append(want, rec.take())
	}

	h := startHarness(t, newLayout(t))
	for i, st := range script {
		if st.connect {
			if i > 0 {
				h.endWarden()
			}
			kh := h.keeperHello()
			h.sayHello("warden", "test")
			got := h.collect(want[i], barrierAfter(script, i), kh)
			if got.String() != want[i].String() {
				t.Fatalf("step %d (a warden connects): the keeper answered\n%sthe fake keeper answered\n%s", i, got, want[i])
			}
			continue
		}
		h.send(st.msg)
		if got := h.collect(want[i], barrierAfter(script, i)); got.String() != want[i].String() {
			t.Fatalf("step %d (%s %s): the keeper answered\n%sthe fake keeper answered\n%s", i, st.msg.Type, st.msg.ID,
				got, want[i])
		}
	}
}

// barrierAfter is the ID of the health request that closes step i of the
// script, or "" for its last step.
func barrierAfter(script []contractStep, i int) string {
	if i == len(script)-1 {
		return ""
	}
	return fmt.Sprintf("barrier-%d", i)
}

// contractSilence bounds the wait for an answer the fake keeper gave and the
// keeper has not (yet) given.
const contractSilence = 15 * time.Second

// collect gathers the keeper's answers to one step (starting with first, when
// given): until it has as many replies and states as want, then, so an
// answer the fake keeper did not give shows, up to the reply to a health
// request with the ID barrier, or, when barrier is "" (the script's last
// step), for a moment more.
func (h *harness) collect(want heard, barrier string, first ...ipc.Message) heard {
	h.t.Helper()
	got := heard{states: map[string][]string{}}
	for _, m := range first {
		got.add(m)
	}
	enough := func() bool {
		gr, gs := got.count()
		wr, ws := want.count()
		if gr < wr {
			return false
		}
		for f, n := range ws {
			if gs[f] < n {
				return false
			}
		}
		return true
	}
	// next takes one message of the keeper, or returns false at until. A service
	// that it tells of as running can be stopped by the next step.
	next := func(until <-chan time.Time) (m ipc.Message, ok bool) {
		defer func() { h.waitTrap(m) }()
		select {
		case m := <-h.replys:
			return m, true
		case m := <-h.events:
			return m, true
		case m := <-h.hellos:
			return m, true
		case <-until:
			return ipc.Message{}, false
		}
	}
	// Short of answers, a keeper that stays silent this long has given all
	// it will: every step's answers follow from real processes ending or
	// starting, never from a wait of the keeper's own.
	for !enough() {
		m, ok := next(within(contractSilence))
		if !ok {
			h.t.Fatalf("the keeper gave only\n%swhere the fake keeper gave\n%slog:\n%s", got, want, h.logText())
		}
		got.add(m)
	}
	if barrier != "" {
		// The keeper answers in order, so whatever it says about this step
		// comes before the reply to a health request sent now; a message
		// that comes later still shows, under a later step.
		h.send(ipc.Message{Type: ipc.TypeHealth, ID: barrier})
		for {
			m, ok := next(within(contractSilence))
			if !ok {
				h.t.Fatalf("no reply to the health request %s; log:\n%s", barrier, h.logText())
			}
			if m.Type == ipc.TypeHealthReply && m.ID == barrier {
				return got
			}
			got.add(m)
		}
	}
	quiet := within(100 * time.Millisecond)
	for {
		m, ok := next(quiet)
		if !ok {
			break
		}
		got.add(m)
	}
	return got
}
