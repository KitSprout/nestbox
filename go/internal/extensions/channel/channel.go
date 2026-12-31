// Package channel is the warden's end of the channels of the extensions' background
// services: one JSON object to a line, on the standard input and output of the program,
// which the keeper passes on whole. It opens each channel, answers what the program asks
// as nestbox api does, takes what it says of itself, and hands it what is for it.
//
// A channel is of one run of the program, known by its process. A line of a run that has
// ended is carried out where it asks for something, since it was written while that ran,
// but is not answered, and says nothing of the run after it. The program may have been
// there before this warden: what it wrote meanwhile counts, also before it has answered
// this warden's hello.
package channel

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
)

const (
	// helloWait is how long a program may take to answer the hello.
	//
	//nestbox:fixed ext_hello_wait
	helloWait = 30 * time.Second
	// batch is how many requests of one channel are answered at a time, so that a program
	// that writes a great many does not hold up the others.
	batch = 100
	// strayWait is how long the lines that are no envelopes gather for the service's log,
	// strayMax how many of them are written then, and answered, and strayCut how much of each.
	strayWait = 10 * time.Second
	strayMax  = 50
	strayCut  = 1000
)

// Host is what the module extensions gives.
type Host interface {
	// Config is what the extension name is told of itself, and how many items it may have
	// at once.
	Config(name string) (*envelope.Config, int, error)
	// Answer answers the requests of the extension name in their order, and calls done in
	// the loop with the answers.
	Answer(name string, asked []envelope.Envelope, done func([]envelope.Answer))
	// Acknowledged gives what the extension says of what it was handed to who handed it
	// over; false where nothing waits for it.
	Acknowledged(name, id string, said ack.Said) (known bool, err error)
	// Says keeps what the run pid says of itself.
	Says(name string, pid int, change func(*extform.Says))
	// Opened is told that the channel of the extension name is open.
	Opened(name string)
}

// Channels are the channels of all extensions. The warden's loop alone uses them.
type Channels struct {
	c     core.Core
	host  Host
	of    map[string]*line
	asked map[string]*asked
	stray map[string]*stray
	waits map[string][]*waiting
	flows map[string]*flow
}

// line is the channel of one run.
type line struct {
	name string
	pid  int
	// earlier: the run was there before this warden heard of it, so what it writes may be
	// older than the hello, and answer that of the warden before.
	earlier bool
	hello   string // the id of the hello
	greeted bool   // that was written
	open    bool
	mute    bool // it did not answer in time
	tries   int
	refused bool // the last line was not taken
	again   *core.Timer
	told    []byte // the configuration that the program has
	// stopping: it was told that it is about to be stopped.
	stopping bool
	// away: a line did not reach the keeper; window is how many items it was told it may have.
	away   bool
	window int
	handed map[string]*handed
	given  int // how many things it was handed
}

// handed is something that the program was handed and has said nothing of.
type handed struct {
	done func(extform.Outcome)
	late *core.Timer
	item bool // an item of the inbox
	nth  int  // which of the things that it was handed
}

// waiting is something that waits for the channel to open.
type waiting struct {
	e     envelope.Envelope
	limit time.Duration
	done  func(extform.Outcome)
	late  *core.Timer
}

// asked are the requests of an extension's runs that are to be answered, in their order.
type asked struct {
	busy  bool
	queue []request
}

type request struct {
	pid   int
	bytes int // of its line
	e     envelope.Envelope
}

// stray are lines that are no envelopes, for the service's log.
type stray struct {
	pid   int
	lines []string
	more  int
}

// New follows the channels; the keeper's messages begin them.
func New(c core.Core, h Host) *Channels {
	x := &Channels{c: c, host: h, of: map[string]*line{}, asked: map[string]*asked{}, stray: map[string]*stray{}, waits: map[string][]*waiting{}, flows: map[string]*flow{}}
	c.On(core.OnKeeper(x.hear))
	return x
}

// hear takes the keeper's messages in the order in which it tells them: a run's start,
// its lines, its end.
func (x *Channels) hear(m ipc.Message) {
	switch m.Type {
	case ipc.TypeHello:
		for _, p := range m.Services {
			x.state(p, true)
		}
	case ipc.TypeHealthReply:
		for _, p := range m.Services {
			x.state(p, false)
		}
	case ipc.TypeServiceState:
		if m.Proc != nil {
			x.state(*m.Proc, false)
		}
	case ipc.TypeChannelOut:
		if m.Kind == ipc.KindExtension {
			if m.Held {
				x.held(m.Name)
			}
			asks := false
			defer func() { // also where the line made its handler fail
				if !asks {
					x.took(m.Name, len(m.Line))
				}
			}()
			asks = x.wrote(m)
		}
	case ipc.TypePendingRecords:
		for _, r := range m.Records {
			if r.Kind == ipc.RecordChannelLost && r.Service != nil {
				x.c.Log().Warn("extensions.channel", "lines_lost", "lines that a background service had written were lost with the keeper that held them",
					"extension", r.Service.Name, "lines", r.Detail)
			}
		}
	}
}

// state follows the runs.
func (x *Channels) state(p ipc.ServiceProc, earlier bool) {
	if p.Kind != ipc.KindExtension {
		return
	}
	l := x.of[p.Name]
	switch {
	case p.State == ipc.StateRunning && l != nil && l.pid == p.PID, p.State == ipc.StateStarting:
		return
	case l != nil:
		x.end(l, p)
	}
	if p.State != ipc.StateRunning || p.PID == 0 {
		return
	}
	if spec, ok := x.c.Facts().Spec(p.Service); !ok || spec.Channel != ipc.ChannelStdio {
		return
	}
	l = &line{name: p.Name, pid: p.PID, earlier: earlier, hello: newID(), handed: map[string]*handed{}}
	x.of[p.Name] = l
	x.quiet(p.Name)
	x.greet(l)
}

// end follows the end of the run of l, which p tells, or the run after it.
func (x *Channels) end(l *line, p ipc.ServiceProc) {
	delete(x.of, l.name)
	l.again.Stop()
	x.writeStray(l.name)
	o := extform.Outcome{End: extform.Fault, Reason: "its background service ended without saying what became of it"}
	if l.stopping || p.Asked || p.State == ipc.StateRunning {
		o = extform.Outcome{End: extform.Later, Reason: "its background service was stopped"}
	}
	first := true
	for _, id := range slices.SortedFunc(maps.Keys(l.handed), func(a, b string) int { return l.handed[a].nth - l.handed[b].nth }) {
		of := o
		if l.handed[id].item { // the oldest one has the fault, so that one that ends the program each time does not hold up the rest
			of.Never = o.End == extform.Later || !first
			first = false
		}
		l.finish(id, of)
	}
}

func (l *line) finish(id string, o extform.Outcome) {
	if h := l.handed[id]; h != nil {
		delete(l.handed, id)
		h.late.Stop()
		h.done(o)
	}
}

// here says whether l is still the channel of its extension.
func (x *Channels) here(l *line) bool { return x.of[l.name] == l }

// greet writes the hello, and again after each of the waits while it is not answered. An
// answer that comes late opens the channel all the same.
func (x *Channels) greet(l *line) {
	cfg, window, err := x.host.Config(l.name)
	if err != nil {
		x.c.Log().WarnErr("extensions.channel", logx.Code(err, "config"), "the channel of a background service cannot be opened yet", "extension", l.name)
		l.tries++
		x.greetAt(l, x.c.Now().Add(ack.Wait(l.tries)))
		return
	}
	l.told, l.greeted, l.window = known(cfg), true, window
	x.write(l, envelope.Envelope{Type: envelope.TypeHello.Name, ID: l.hello, Body: &envelope.Hello{Nestbox: x.c.Version(), Host: &envelope.Host{Name: x.c.Host()},
		Window: window, Config: cfg}}, nil)
	if !x.here(l) {
		return
	}
	l.again = x.c.At(x.c.Now().Add(helloWait), core.Act, "extensions.hello", func() {
		if !x.here(l) || l.open {
			return
		}
		if l.tries++; !l.mute {
			l.mute = true
			x.c.Log().Warn("extensions.channel", "no_hello", "a background service did not answer on its channel", "extension", l.name)
		}
		x.greetAt(l, x.c.Now().Add(ack.Wait(l.tries)))
	})
}

func (x *Channels) greetAt(l *line, at time.Time) {
	l.again = x.c.At(at, core.Act, "extensions.hello", func() {
		if x.here(l) && !l.open {
			x.greet(l)
		}
	})
}

// known is a configuration as it is compared.
func known(cfg *envelope.Config) []byte {
	b, _ := envelope.Encode(envelope.Envelope{Type: envelope.TypeNotice.Name, ID: "c", Body: &envelope.Notice{What: envelope.NoticeConfigChanged, Config: cfg}})
	return b
}

// newID is an id of nestbox's own.
func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // it never fails
	return "nb-" + hex.EncodeToString(b)
}

// write gives the program a line; refused, where given, is told that it did not get it. What
// stands in it goes into no log.
func (x *Channels) write(l *line, e envelope.Envelope, refused func(code string)) {
	text, err := envelope.Encode(e)
	if err != nil {
		x.c.Log().Error("extensions.channel", logx.Code(err, "envelope"), "a line for a background service could not be written", "extension", l.name, "type", e.Type)
		if refused != nil {
			refused(ipc.CodeBadLine)
		}
		return
	}
	x.c.Services().Keeper(ipc.Message{Type: ipc.TypeChannelIn, Service: ipc.Extension(l.name), PID: l.pid, Line: string(text)}, func(a ipc.Message) {
		first := !l.refused
		if l.refused = a.Refused(); !l.refused {
			return
		}
		if first && a.Code != ipc.CodeNoChannel { // else the run has ended, which the keeper tells too
			x.c.Log().Warn("extensions.channel", "line_refused", "a background service did not get a line", "extension", l.name, "type", e.Type, "code", a.Code)
		}
		if refused != nil {
			refused(a.Code)
		}
	})
}

// wrote takes a line that a program wrote; asks says that it is a request, which is dealt
// with once it is answered.
func (x *Channels) wrote(m ipc.Message) (asks bool) {
	name := m.Name
	l := x.of[name]
	if l != nil && l.pid != m.PID {
		l = nil // of a run before: nobody hears an answer
	}
	if m.Lost > 0 {
		x.c.Log().Warn("extensions.channel", "lines_lost", "a background service wrote more than was kept until its lines could be taken", "extension", name, "lines", m.Lost)
		return false
	}
	text := []byte(m.Line)
	if m.Cut == "" && len(bytes.TrimSpace(text)) == 0 {
		return false
	}
	var e envelope.Envelope
	var refused *envelope.Error
	switch m.Cut {
	case "":
		e, refused = envelope.DecodeSaid(text)
	case ipc.CutTooLong:
		refused = envelope.Refuse(envelope.BadArguments, "the line is longer than %d bytes", envelope.ChannelLineMax)
	default: // the program ended in it
		x.strays(name, m.PID, m.Line)
		return false
	}
	if refused == nil && l != nil && !l.open && !l.earlier && e.Type != envelope.TypeHello.Name {
		refused = envelope.Refuse(envelope.BadArguments, "the channel is not open: the first line answers the hello")
	}
	if refused != nil {
		// A program that prints without end is not told of each line.
		if e.Type != "" || x.strays(name, m.PID, m.Line) {
			x.answer(l, e.ID, envelope.Answer{Error: refused})
		}
		return false
	}
	switch body := e.Body.(type) {
	case *envelope.Hello:
		x.greeted(l, e.ID)
	case *envelope.Ack:
		if l == nil && body.Outcome != envelope.OutcomeDone {
			return false // its run has ended, and with that what it had was given back
		}
		known, _ := x.host.Acknowledged(name, e.ID, ack.SaidOf(body)) // one not kept: it is handed over again
		if f := x.flowOf(name); !known && (f.unasked.IsZero() || x.c.Now().Sub(f.unasked) >= strayWait) {
			f.unasked = x.c.Now()
			x.c.Log().Info("extensions.channel", "a background service acknowledged what does not wait for it", "extension", name, "id", e.ID)
		}
	case *envelope.Health:
		if l != nil {
			at := x.c.Now().UTC()
			x.host.Says(name, l.pid, func(s *extform.Says) {
				s.Health = &extform.Health{State: body.State, Message: ack.Line(body.Message), At: at}
			})
		}
	case *envelope.Page:
		if _, err := manifest.PageAddress(body.URL); err != nil {
			x.answer(l, e.ID, envelope.Answer{Error: envelope.Refuse(envelope.BadArguments, "url: %v", err)})
		} else if l != nil {
			x.host.Says(name, l.pid, func(s *extform.Says) { s.Page = body.URL })
		}
	default:
		q := x.asked[name]
		if q == nil {
			q = &asked{}
			x.asked[name] = q
		}
		q.queue = append(q.queue, request{m.PID, len(m.Line), e})
		x.ask(name, q)
		return true
	}
	return false
}

// greeted opens the channel, once.
func (x *Channels) greeted(l *line, id string) {
	switch {
	case l == nil:
	case id != l.hello && !l.earlier: // else it can be that of the warden before
		x.answer(l, id, envelope.Answer{Error: envelope.Refuse(envelope.BadArguments, "there was no hello with this id")})
	case id != l.hello || l.open:
	default:
		l.open, l.mute = true, false
		l.again.Stop()
		x.c.Log().Info("extensions.channel", "the channel of a background service is open", "extension", l.name)
		waits := x.waits[l.name]
		delete(x.waits, l.name)
		for _, w := range waits {
			w.late.Stop()
			x.Hand(l.name, w.e, w.limit, w.done)
		}
		x.host.Opened(l.name)
		x.Changed(l.name)
	}
}

// ask has the requests that wait answered, some at a time.
func (x *Channels) ask(name string, q *asked) {
	if q.busy || len(q.queue) == 0 {
		return
	}
	now := q.queue[:min(batch, len(q.queue))]
	q.queue, q.busy = q.queue[len(now):], true
	list := make([]envelope.Envelope, len(now))
	for i, r := range now {
		list[i] = r.e
	}
	x.host.Answer(name, list, func(answers []envelope.Answer) {
		q.busy = false
		for _, r := range now {
			x.took(name, r.bytes)
		}
		for i, a := range answers {
			if l := x.of[name]; l != nil && l.pid == now[i].pid {
				x.answer(l, list[i].ID, a)
			}
		}
		if len(q.queue) == 0 {
			delete(x.asked, name)
		}
		x.ask(name, q)
	})
}

// answer answers a line of the run of l, nil for one that has ended.
func (x *Channels) answer(l *line, id string, a envelope.Answer) {
	if l != nil {
		x.write(l, envelope.Envelope{Type: envelope.TypeAnswer.Name, ID: id, Body: &a}, nil)
	}
}

// strays keeps a line that is no envelope for the service's log; false where so many came
// already that it is only counted.
func (x *Channels) strays(name string, pid int, text string) bool {
	s := x.stray[name]
	if s != nil && s.pid != pid {
		x.writeStray(name)
		s = nil
	}
	if s == nil {
		s = &stray{pid: pid}
		x.stray[name] = s
		x.c.At(x.c.Now().Add(strayWait), core.Act, "extensions.stray", func() {
			if x.stray[name] == s {
				x.writeStray(name)
			}
		})
	}
	if len(s.lines) == strayMax {
		s.more++
		return false
	}
	if len(text) > strayCut {
		text = strings.ToValidUTF8(text[:strayCut], "") + "..."
	}
	s.lines = append(s.lines, "  "+text) // no line of it is taken for a heading of the log
	return true
}

func (x *Channels) writeStray(name string) {
	s := x.stray[name]
	if s == nil {
		return
	}
	delete(x.stray, name)
	what := "wrote on its channel what is no envelope"
	if s.more > 0 {
		what += ", more of it than is kept here"
	}
	x.c.Services().Note(ipc.Extension(name), s.pid, what+":", s.lines)
	x.c.Log().Warn("extensions.channel", "no_envelope", "a background service wrote on its channel what is no envelope; its log has it", "extension", name, "lines", len(s.lines)+s.more)
}

// Changed tells the program its configuration where that is another than it has.
func (x *Channels) Changed(name string) {
	l := x.of[name]
	if l != nil && !l.greeted { // what kept the hello back may be repaired
		if _, _, err := x.host.Config(name); err == nil {
			l.again.Stop()
			x.greet(l)
		}
		return
	}
	if l == nil || !l.open || l.stopping {
		return
	}
	cfg, _, err := x.host.Config(name)
	if err != nil {
		return // as while its manifest does not read; what it has counts on
	}
	now := known(cfg)
	if bytes.Equal(now, l.told) {
		return
	}
	l.told = now
	x.write(l, envelope.Envelope{Type: envelope.TypeNotice.Name, ID: newID(), Body: &envelope.Notice{What: envelope.NoticeConfigChanged, Config: cfg}}, func(string) {
		l.told = nil // it is told with the next change, or by the next hello
	})
}

// Tell has the program told its configuration with the next change, also where that shows
// none: a secret setting has a new value.
func (x *Channels) Tell(name string) {
	if l := x.of[name]; l != nil && l.greeted {
		l.told = nil
	}
}

// ChangedAll is Changed for every extension that has a channel open.
func (x *Channels) ChangedAll() {
	for name := range x.of {
		x.Changed(name)
	}
}

// Stopping tells the program that it is about to be stopped. It is called before the keeper
// is asked to: that gives the program what was written so far before it interrupts it.
func (x *Channels) Stopping(name string) {
	if l := x.of[name]; l != nil && l.open && !l.stopping {
		l.stopping = true
		x.write(l, envelope.Envelope{Type: envelope.TypeNotice.Name, ID: newID(), Body: &envelope.Notice{What: envelope.NoticeStopping}}, nil)
	}
}

// Stays says that a stop did not come about.
func (x *Channels) Stays(name string) {
	if l := x.of[name]; l != nil && l.stopping {
		l.stopping = false
		x.Changed(name)
		x.host.Opened(name) // what was kept back goes on
	}
}

// Room is how many items the program of the extension name may have at once, as it was told;
// 0 while it takes nothing.
func (x *Channels) Room(name string) int {
	if l := x.of[name]; l != nil && l.open && !l.stopping && !l.away {
		return l.window
	}
	return 0
}

// awayWait is how long nothing is handed to a program after the keeper could not be reached.
const awayWait = strayWait

// missed notes that a line for l did not reach the keeper, and has what waits go on later.
func (x *Channels) missed(l *line) {
	if l.away {
		return
	}
	l.away = true
	x.c.At(x.c.Now().Add(awayWait), core.Act, "extensions.keeper_away", func() {
		if l.away = false; x.here(l) && l.open {
			x.host.Opened(l.name)
		}
	})
}

// Mute says whether the program of the extension name did not answer in time.
func (x *Channels) Mute(name string) bool {
	l := x.of[name]
	return l != nil && l.mute
}

// wait keeps what is for the program until its channel opens, for as long as a program may
// take for that: a service that has just been added or started is about to.
func (x *Channels) wait(name string, w *waiting, why string) {
	x.waits[name] = append(x.waits[name], w)
	w.late = x.c.At(x.c.Now().Add(helloWait), core.Act, "extensions.channel_waits", func() {
		x.waits[name] = slices.DeleteFunc(x.waits[name], func(o *waiting) bool { return o == w })
		w.done(extform.Outcome{End: extform.Later, Reason: why})
	})
}

// Hand gives the program something that it acknowledges within limit, once its channel is
// open; done gets what became of it, once.
func (x *Channels) Hand(name string, e envelope.Envelope, limit time.Duration, done func(extform.Outcome)) {
	l := x.of[name]
	later := func(why string) { done(extform.Outcome{End: extform.Later, Reason: why}) }
	switch {
	case l == nil:
		x.wait(name, &waiting{e: e, limit: limit, done: done}, "its background service does not run")
		return
	case !l.open && !l.mute:
		x.wait(name, &waiting{e: e, limit: limit, done: done}, "its background service has not opened its channel")
		return
	case !l.open:
		later("its background service has not opened its channel")
		return
	case l.stopping:
		later("its background service is being stopped")
		return
	}
	l.given++
	h := &handed{done: done, item: e.Type == envelope.TypeItem.Name, nth: l.given}
	l.handed[e.ID] = h
	h.late = x.c.At(x.c.Now().Add(limit), core.Act, "extensions.handed", func() {
		l.finish(e.ID, extform.Outcome{End: extform.Fault, Reason: "its background service did not say what became of it within " + limit.String()})
	})
	x.write(l, e, func(code string) {
		o := extform.Outcome{End: extform.Later, Reason: "its background service does not read its channel"}
		switch code {
		case ipc.CodeNoChannel:
			o.Reason, o.Never = "its background service has ended", h.item
		case ipc.CodeLineTooLong, ipc.CodeBadLine:
			o = extform.Outcome{End: extform.Fault, Reason: "it is too long for the channel of its background service"}
		case ipc.CodeNotSent, ipc.CodeNoKeeper:
			o.Reason, o.Never = "it could not be written to its background service", h.item
		}
		if o.Never {
			x.missed(l)
		}
		l.finish(e.ID, o)
	})
}

// Said takes what the extension said of something it was handed, whichever way it said it.
func (x *Channels) Said(name, id string, said ack.Said) {
	if l := x.of[name]; l != nil {
		l.finish(id, extform.OutcomeOf(said))
	}
}
