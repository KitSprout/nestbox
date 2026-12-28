package services

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

var (
	web   = ipc.Folder("web")
	notes = ipc.Extension("notes")
	day   = time.Date(2027, 3, 2, 14, 0, 0, 0, time.UTC)
)

// stage plays a keeper with one service, and the wardens that listen to it, one
// after another over the same records.
type stage struct {
	t      *testing.T
	of     ipc.Service
	now    time.Time
	timers map[int]timer
	timed  int
	book   *Book
	writes int
	listed bool

	// The keeper.
	keeper  string
	started int // runs of every keeper
	pid     int
	start   time.Time
	total   int
	last    ipc.ServiceProc
	pending []ipc.Record
	away    bool // no warden listens
	deaf    bool // the warden is dying: what is written to it is lost

	// ended are the ends the book told of.
	ended []End
}

type timer struct {
	at time.Time
	f  func()
}

func newStage(t *testing.T, of ipc.Service) *stage {
	s := &stage{t: t, of: of, now: day, keeper: "k1", listed: true, timers: map[int]timer{}}
	s.warden(map[ipc.Service]Record{})
	return s
}

// warden starts a warden over the records of before and lets the keeper greet it.
func (s *stage) warden(records map[ipc.Service]Record) {
	s.timers = map[int]timer{}
	s.book = NewBook(Options{Now: func() time.Time { return s.now },
		At: func(at time.Time, f func()) func() {
			s.timed++
			id := s.timed
			s.timers[id] = timer{at, f}
			return func() { delete(s.timers, id) }
		},
		Write:  func(_ ipc.Service, _ func(*store.Tx) error, after func()) { s.writes++; after() },
		Listed: func(ipc.Service) bool { return s.listed },
		Ended:  func(e End) { s.ended = append(s.ended, e) }})
	s.book.records = maps.Clone(records)
	s.away, s.deaf = false, false
	var states []ipc.ServiceProc
	if s.last.State != "" {
		states = append(states, s.last)
	}
	s.book.Hello(s.keeper, states)
	if s.pending != nil {
		s.book.Away(s.pending)
		s.pending = nil
	}
	if s.last.State != "" {
		s.book.Hear(s.last)
	}
	s.book.Settled()
	s.pass(0)
}

// leave ends the warden; the keeper notes what happens until the next one.
func (s *stage) leave() { s.away = true }

func (s *stage) back() { s.warden(s.book.records) }

func (s *stage) pass(d time.Duration) {
	s.now = s.now.Add(d)
	if s.away || s.deaf {
		return
	}
	for id, tm := range s.timers {
		if !tm.at.After(s.now) {
			delete(s.timers, id)
			tm.f()
		}
	}
}

func (s *stage) say(state string, code *int, asked bool) {
	p := ipc.ServiceProc{Service: s.of, State: state, Restarts: s.total, Since: s.now, ExitCode: code, Asked: asked}
	if state == ipc.StateRunning {
		p.PID, p.Start = s.pid, s.start
	}
	s.last = p
	switch {
	case s.deaf:
	case s.away && state == ipc.StateExited:
		noted := p
		noted.PID, noted.Start = s.pid, s.start
		s.pending = append(s.pending, ipc.Record{At: s.now, Kind: ipc.RecordServiceExited, Service: &s.of, Proc: &noted})
	case !s.away:
		s.book.Hear(p)
	}
}

func (s *stage) run() {
	s.started++
	s.pid, s.start = 100+s.started, s.now
	s.say(ipc.StateRunning, nil, false)
}

// crash ends the run by itself; the keeper starts the next after wait.
func (s *stage) crash(code int, wait time.Duration) {
	s.say(ipc.StateExited, &code, false)
	s.pid = 0
	s.total++
	if wait > 0 {
		s.say(ipc.StateBackoff, &code, false)
		s.pass(wait)
	}
	s.run()
}

// restart is one the warden asks for.
func (s *stage) restart() {
	code := 0
	s.say(ipc.StateExited, &code, true)
	s.pid = 0
	s.run()
}

// stop ends the run on the warden's word, or by a hold after its end.
func (s *stage) stop() {
	code := 0
	s.say(ipc.StateStopped, &code, true)
	s.pid = 0
}

// reboot is a new keeper, with the records the old one kept.
func (s *stage) reboot() {
	s.keeper, s.total, s.pid, s.last = s.keeper+"'", 0, 0, ipc.ServiceProc{}
	for i := range s.pending {
		s.pending[i].Earlier = true
	}
}

func (s *stage) want(restarts, short int) Record {
	s.t.Helper()
	r, ok := s.book.Of(s.of)
	if !ok || r.Restarts != restarts || r.ShortEnds != short {
		s.t.Fatalf("restarts %d, short runs in a row %d; want %d and %d (%+v)", r.Restarts, r.ShortEnds, restarts, short, r)
	}
	return r
}

func TestARecordFollowsTheRunsOfAService(t *testing.T) {
	t.Parallel()
	s := newStage(t, web)
	s.run()
	if r := s.want(0, 0); !r.Started.Equal(day) || !r.Ended.IsZero() || r.ExitCode != nil {
		t.Fatalf("a first run: %+v", r)
	}
	s.pass(time.Minute)
	s.crash(3, 0)
	if r := s.want(1, 1); !r.Ended.Equal(day.Add(time.Minute)) || *r.ExitCode != 3 || r.Asked || !r.Started.Equal(r.Ended) {
		t.Fatalf("a crash: %+v", r)
	}
	s.pass(time.Second)
	s.crash(3, 10*time.Second)
	s.want(2, 2)
	s.pass(Stable - time.Second)
	s.want(2, 2)
	s.pass(time.Second)
	s.want(2, 0) // the run is no short one, while it goes on
	s.pass(time.Second)
	s.crash(4, 0)
	s.want(3, 0)                                         // nor when it ends
	s.restart()                                          // nestbox's own: a new version, a repair
	if r := s.want(3, 0); !r.Asked || *r.ExitCode != 0 { // no start that followed an end of its own
		t.Fatalf("a restart that was asked for: %+v", r)
	}
	s.stop() // a folder without its network
	s.pass(time.Hour)
	s.run()
	s.want(3, 0)
}

func TestAStartOnPurposeBeginsTheRecordAnew(t *testing.T) {
	t.Parallel()
	s := newStage(t, web)
	s.run()
	s.crash(1, 0)
	s.crash(1, 10*time.Second)
	s.want(2, 2)
	s.book.OnPurpose(web)
	s.restart()
	s.want(0, 0)
	s.crash(1, 0)
	s.want(1, 1)
	// While the service waits for its next start, which the keeper has counted.
	code := 1
	s.say(ipc.StateExited, &code, false)
	s.total++
	s.say(ipc.StateBackoff, &code, false)
	s.want(2, 2)
	s.book.OnPurpose(web)
	s.run()
	s.want(0, 0)
	// The warden ends between the user's word and the start.
	s.crash(1, 0)
	s.book.OnPurpose(web)
	s.leave()
	s.restart()
	s.back()
	s.want(0, 0)
	s.restart()
	s.want(0, 0)
}

func TestAStartThatIsRefusedCounts(t *testing.T) {
	t.Parallel()
	s := newStage(t, notes)
	refused := ipc.ExitStartRefused
	for i := range 3 {
		s.say(ipc.StateExited, &refused, false)
		s.total++
		s.pass(10 * time.Millisecond)
		s.say(ipc.StateBackoff, &refused, false)
		s.pass(time.Minute)
		if r := s.want(i+1, i+1); !r.Started.IsZero() || *r.ExitCode != refused {
			t.Fatalf("%+v", r)
		}
	}
	s.run()
	s.want(3, 3)
}

func TestTheSameStateToldAgainWritesNothing(t *testing.T) {
	t.Parallel()
	s := newStage(t, web)
	s.run()
	s.crash(1, 0)
	code := 1
	again := func(what string) {
		t.Helper()
		n := s.writes
		for range 5 {
			s.book.Hear(s.last)
		}
		if s.writes != n {
			t.Fatalf("%s told again was written %d times", what, s.writes-n)
		}
		s.leave()
		s.back()
		if s.writes != n {
			t.Fatalf("%s told to the next warden was written %d times", what, s.writes-n)
		}
	}
	again("a run")
	s.say(ipc.StateExited, &code, false)
	again("an end")
	s.total++
	s.say(ipc.StateBackoff, &code, false)
	again("a wait")
	s.say(ipc.StateHeld, &code, false)
	again("a hold")
	s.run()
	s.stop()
	again("a stop")
	s.want(2, 2)
	refused := ipc.ExitStartRefused
	s.pass(time.Second)
	s.say(ipc.StateExited, &refused, false)
	again("a start that was refused")
	s.want(2, 3) // it came after a stop; the next one follows it
}

// What a warden hears after it was away is what it would have heard.
func TestTheFiguresHoldWhileNoWardenListens(t *testing.T) {
	t.Parallel()
	s := newStage(t, web)
	s.run()
	s.pass(time.Minute)
	s.leave()
	s.crash(1, 0)
	s.pass(time.Minute)
	s.crash(2, 10*time.Second)
	s.back()
	r := s.want(2, 2)
	if *r.ExitCode != 2 || !r.Ended.Equal(day.Add(2*time.Minute)) || !r.Started.Equal(r.Ended.Add(10*time.Second)) {
		t.Fatalf("%+v", r)
	}
	s.leave()
	s.pass(Stable + time.Minute) // a long run, then one that is short
	s.crash(3, 0)
	s.pass(time.Second)
	s.crash(3, 0)
	s.back()
	s.want(4, 1)
	s.leave()
	s.pass(Stable)
	s.back()
	s.want(4, 0) // the run became a long one meanwhile
}

// The keeper wrote what happened to a warden that never read it: its own count still
// tells how often, and the state it is in how the last run ended.
func TestWhatADyingWardenDidNotReadIsNotLost(t *testing.T) {
	t.Parallel()
	s := newStage(t, web)
	s.run()
	s.pass(time.Second)
	s.deaf = true
	s.crash(5, 0)
	s.crash(5, 10*time.Second)
	s.crash(5, 30*time.Second)
	s.back()
	if r := s.want(3, 3); !r.Ended.IsZero() || r.ExitCode != nil {
		t.Fatalf("an end that nobody was told of was made up: %+v", r)
	}
	s.deaf = true
	code := 6
	s.say(ipc.StateExited, &code, false)
	s.pid = 0
	s.total++
	s.say(ipc.StateBackoff, &code, false)
	s.back()
	if r := s.want(4, 4); *r.ExitCode != 6 || !r.Ended.Equal(s.now) {
		t.Fatalf("%+v", r)
	}
	s.run()
	s.want(4, 4)
	// How long the runs were cannot be known here, so none is called short.
	s.pass(Stable)
	s.want(4, 0)
	s.deaf = true
	s.crash(5, 0)
	s.pass(time.Hour)
	s.crash(5, 0)
	s.back()
	s.want(6, 0)

	// Nor is one whose end alone was told.
	s.crash(5, 0)
	s.want(7, 1)
	s.deaf = true
	s.crash(5, 0)
	s.pass(time.Hour)
	s.say(ipc.StateExited, &code, false)
	s.back()
	if r := s.want(8, 1); *r.ExitCode != 6 || !r.Ended.Equal(s.now) {
		t.Fatalf("%+v", r)
	}
	s.total++
	s.run()
	s.deaf = true
	s.crash(5, 0)
	code = 7
	s.say(ipc.StateExited, &code, false)
	s.total++
	s.say(ipc.StateBackoff, &code, false)
	s.back()
	if r := s.want(11, 3); *r.ExitCode != 7 || !r.Ended.Equal(s.now) {
		t.Fatalf("the end that the state tells: %+v", r)
	}
}

func TestAnotherKeeperCountsFromItsOwnStart(t *testing.T) {
	t.Parallel()
	s := newStage(t, notes)
	s.run()
	s.crash(1, 0)
	s.crash(1, 0)
	before := s.want(2, 2)
	s.leave()
	s.reboot()
	s.back()
	s.want(2, 2) // it runs nothing yet
	s.run()
	if r := s.want(2, 2); !r.Ended.Equal(before.Ended) {
		t.Fatalf("the end of a run that ended with its keeper was made up: %+v", r)
	}
	s.crash(1, 0)
	s.want(3, 3)

	// The old keeper noted two ends, and the new one started the service and saw it
	// end twice, before a warden came. That the service ran once more under the old one
	// after the second end was told to nobody.
	s.leave()
	s.crash(1, 0)
	s.crash(1, 0)
	s.reboot()
	s.run()
	s.crash(1, 0)
	s.crash(1, 0)
	s.back()
	s.want(7, 7)

	// A keeper that another version took the place of in the same process counts from
	// 0 again.
	s.leave()
	s.reboot()
	s.keeper = s.book.keeper
	s.run()
	s.pass(Stable)
	s.total++
	s.run()
	s.back()
	s.want(8, 7)
}

func TestAServiceAddedAgainBeginsAnew(t *testing.T) {
	t.Parallel()
	s := newStage(t, notes)
	s.run()
	s.crash(1, 0)
	s.want(1, 1)
	s.listed = false
	s.book.Keep([]ipc.Service{web})
	if _, ok := s.book.Of(notes); ok {
		t.Fatal("the record of a removed service stayed")
	}
	s.book.Hear(s.last) // a health answer while it ends
	s.listed = true     // added again before it has ended
	s.book.Hear(s.last)
	code := 0
	s.say(ipc.StateExited, &code, true)
	if r, ok := s.book.Of(notes); ok {
		t.Fatalf("it took the end of the one before it: %+v", r)
	}
	s.run()
	if r := s.want(0, 0); !r.Ended.IsZero() {
		t.Fatalf("%+v", r)
	}
	s.crash(1, 0)
	s.want(1, 1)
}

// A warden's first messages from its keeper can hold what happened since it was
// started before what happened while none ran.
func TestWhatIsToldBeforeTheRecordsIsTakenAfterThem(t *testing.T) {
	t.Parallel()
	s := newStage(t, web)
	s.run()
	s.leave()
	s.pass(time.Second)
	s.crash(1, 0)
	s.pass(time.Second)
	records := s.pending
	s.away = false
	s.book.Hello(s.keeper, []ipc.ServiceProc{s.last})
	s.crash(2, 0)
	s.book.Away(records)
	s.book.Hear(s.last)
	s.book.Settled()
	if r := s.want(2, 2); *r.ExitCode != 2 || !r.Ended.Equal(s.now) {
		t.Fatalf("%+v", r)
	}
}

// Whatever happens and whenever wardens come and go, the figures are those of a
// warden that heard everything.
func TestTheFiguresDoNotDependOnWhoListened(t *testing.T) {
	t.Parallel()
	for seed := range uint64(500) {
		all, some := newStage(t, web), newStage(t, web)
		rnd := rand.New(rand.NewPCG(seed, 1))
		var did []string
		both := func(what string, f func(*stage)) {
			did = append(did, what)
			f(all)
			f(some)
		}
		both("run", (*stage).run)
		for range 40 {
			d := time.Duration(rnd.IntN(700)) * time.Second
			both(fmt.Sprint("pass ", d), func(s *stage) { s.pass(d) })
			switch rnd.IntN(8) {
			case 0, 1, 2:
				wait := time.Duration(rnd.IntN(3)) * 10 * time.Second
				both(fmt.Sprint("crash ", wait), func(s *stage) { s.crash(1, wait) })
			case 3:
				both("asked", (*stage).restart)
			case 4:
				if !some.away {
					both("on purpose", func(s *stage) { s.book.OnPurpose(web); s.restart() })
				}
			case 5:
				did = append(did, "leave")
				some.leave()
			case 6:
				if some.away {
					did = append(did, "back")
					some.back()
				}
			case 7:
				if some.away {
					some.back() // the last run of a keeper that nobody heard of stays unknown
				}
				did = append(did, "reboot")
				some.leave()
				all.reboot()
				some.reboot()
				all.back()
				if rnd.IntN(2) == 0 {
					some.back()
				}
				both("run", (*stage).run)
			}
		}
		if some.away {
			some.back()
		}
		a, b := all.book.records[web], some.book.records[web]
		a.keeper, b.keeper = "", ""
		if !a.same(b) {
			t.Fatalf("seed %d: %v\nheard everything %+v\nheard some       %+v", seed, did, a, b)
		}
	}
}

// A warden on trial gets the keeper's hello, and what happens before its own is
// noted for it: that is newer than what the hello said.
func TestAnEndBetweenTheTwoHellosIsCountedOnce(t *testing.T) {
	t.Parallel()
	for _, crashes := range []int{1, 2, 3} {
		for _, wait := range []time.Duration{0, 10 * time.Second} {
			s := newStage(t, web)
			s.run()
			s.leave()
			hello := s.last
			for range crashes {
				s.pass(time.Second)
				s.crash(1, wait)
			}
			records := s.pending
			s.pending, s.away = nil, false
			s.book.Hello(s.keeper, []ipc.ServiceProc{hello})
			s.book.Away(records)
			s.book.Hear(s.last)
			s.book.Settled()
			s.want(crashes, crashes)
		}
	}
	// The hello came while the service waited for its next start.
	s := newStage(t, web)
	s.run()
	code := 1
	s.leave()
	s.say(ipc.StateExited, &code, false)
	s.total++
	s.pass(time.Millisecond)
	s.say(ipc.StateBackoff, &code, false)
	hello := s.last
	s.run()
	s.pass(time.Second)
	s.crash(1, 0)
	records := s.pending
	s.pending, s.away = nil, false
	s.book.Hello(s.keeper, []ipc.ServiceProc{hello})
	s.book.Away(records)
	s.book.Hear(s.last)
	s.book.Settled()
	s.want(2, 2)
}

// The keeper tries a program that is not there twice within a millisecond.
func TestTwoRefusedStartsAtOnceAreTwo(t *testing.T) {
	t.Parallel()
	s := newStage(t, notes)
	refused := ipc.ExitStartRefused
	s.say(ipc.StateExited, &refused, false)
	s.total++
	s.say(ipc.StateExited, &refused, false)
	s.total++
	s.say(ipc.StateBackoff, &refused, false)
	s.want(2, 2)
}

func TestAStartThatWasCountedIsNotCountedAgainForAnotherKeeper(t *testing.T) {
	t.Parallel()
	s := newStage(t, web)
	s.run()
	s.crash(1, 0)
	code := 1
	s.say(ipc.StateExited, &code, false)
	s.total++
	s.say(ipc.StateBackoff, &code, false)
	s.want(2, 2)
	s.leave()
	s.reboot()
	s.back()
	s.run()
	s.want(2, 2)
}

func TestAServiceTheKeeperIsNotToHoldGetsNoRecord(t *testing.T) {
	t.Parallel()
	s := newStage(t, notes)
	s.listed = false
	s.run()
	if r, ok := s.book.Of(notes); ok || s.writes != 0 {
		t.Fatalf("%+v, %d writes", r, s.writes)
	}
}
