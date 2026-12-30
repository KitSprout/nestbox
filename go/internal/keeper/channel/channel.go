// Package channel is the keeper's part in the channels of services: a service
// whose launch spec has one gets lines from the warden on its standard input
// and writes lines for it on its standard output. The keeper passes them on
// whole and reads none of them.
//
// No program and no warden holds the keeper's loop up. Each run of a service
// with a channel has a goroutine that reads what it writes and one that writes
// what it is to read; what is for the warden goes through the connection's own
// goroutine (link.go). They meet in Hub, under one lock that is never held
// while anything is read or written.
//
// The order, as the warden gets it: the state `running` of a run, its lines,
// the state it ended with. A new warden gets, at its hello, the lines kept of
// runs that have ended, then the records of their ends and the states of now,
// then the lines of the runs that go on.
//
// A line counts as handed over once it is written to the connection; one whose
// write failed is kept for the next warden. What a warden had not read yet when
// it went is gone with it, as is what it read and did not carry out: the next
// one opens the channel anew, and the program says again what had no answer.
//
// The warden says how many lines it has dealt with. Of a run that goes on only
// ipc.ExtChannelWindow are on their way without that word, so the warden never has much to
// do for one program. The lines that go before something said, as the end of their run, go
// at once: they are no more than is kept.
package channel

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

// ExtChannelBuffer is how much of a program's output the keeper keeps for a
// warden that does not take it; then the program is not read any more, and waits
// when it writes. As much waits for a program that does not read, and no line for one is
// longer.
//
//nestbox:fixed ext_channel_buffer
const ExtChannelBuffer = 4 << 20

// ExtLineCost is what each line kept counts beside its bytes: what is kept is also a
// number of lines that a warden deals with in a few seconds, however short they are.
//
//nestbox:fixed ext_line_cost
const ExtLineCost = 100

// readLeast is the least that is read at a time when little room is left.
const readLeast = 4 << 10

// CutKept is how much of a line that is too long is passed on.
const CutKept = 1000

// Hub holds the channels of every service, and the connection to the warden
// as far as what is for it goes through here.
type Hub struct {
	mu      sync.Mutex
	changed *sync.Cond // anything below has changed
	log     *logx.Logger
	os      clock.Clock
	used    bool // a run with a channel was started once
	of      map[ipc.Service]*channel
	turn    []*channel // each channel, the one whose turn it is to give a line first
}

// channel is what one service's programs wrote and no warden has taken yet.
type channel struct {
	runs []*Run // the oldest first
	kept int    // the bytes kept of all of them, with ExtLineCost for each line
	// given counts what was handed over, and known that and what may be: the
	// lines of runs that the warden has been told of.
	given, known uint64
	waited       bool // a program was not read, since enough was kept, and no line told it yet
}

// Run is one run of a program with its two pipes. Something in raw is a
// whole line, a beginning of one (cut), or an empty line in the place of some
// that were given up (lost): marks has the ones that are no whole lines.
type Run struct {
	svc ipc.Service
	pid int
	log *logx.Logger

	out   *os.File
	told  bool   // the warden is told of its start before its lines
	raw   []byte // lines, each with its end, then the beginning of the next
	whole int    // the bytes of the lines
	lines int    // how many they are
	taken int    // how many were taken from it before
	marks []lineMark
	over  bool // the line being read is too long: the rest of it is passed over
	last  bool // the program has ended: what is left is read, whatever is kept
	lost  int  // lines given up at the end, since too much was kept
	done  bool // its output is read to the end, and read closed or about to be
	read  chan struct{}

	in      *os.File
	closed  bool     // its input takes nothing more
	waiting [][]byte // lines for it, the first one being written
	bytes   int
	emptied chan struct{} // closed once nothing waits, when somebody asked
}

type lineMark struct {
	line int // as counted from the run's first
	cut  string
	lost int
}

// New is the hub of a keeper; os is the real clock.
func New(log *logx.Logger, os clock.Clock) *Hub {
	c := &Hub{log: log, os: os, of: map[ipc.Service]*channel{}}
	c.changed = sync.NewCond(&c.mu)
	return c
}

// Start takes over the pipes of a program that has just been started.
func (c *Hub) Start(svc ipc.Service, pid int, in, out *os.File, log *logx.Logger) *Run {
	r := &Run{svc: svc, pid: pid, log: log, in: in, out: out, read: make(chan struct{})}
	c.mu.Lock()
	c.used = true
	ch := c.of[svc]
	if ch == nil {
		ch = &channel{}
		c.of[svc] = ch
		c.turn = append(c.turn, ch)
	}
	ch.front() // forgets the runs that are over
	ch.runs = append(ch.runs, r)
	c.mu.Unlock()
	go c.readRun(ch, r)
	go c.feedRun(r)
	return r
}

// readRun reads what the program writes until it ends, but no more while enough
// is kept.
func (c *Hub) readRun(ch *channel, r *Run) {
	defer close(r.read)
	defer r.out.Close()
	buf := make([]byte, 64<<10)
	for {
		c.mu.Lock()
		for ch.kept >= ExtChannelBuffer && !r.last {
			ch.waited = true
			c.changed.Wait()
		}
		room := len(buf)
		if !r.last {
			room = min(room, max(readLeast, (ExtChannelBuffer-ch.kept)/(1+ExtLineCost)))
		}
		c.mu.Unlock()
		n, err := r.out.Read(buf[:room])
		c.mu.Lock()
		ch.take(r, buf[:n])
		if err != nil {
			ch.finish(r)
		}
		c.changed.Broadcast()
		c.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// take adds what was read of r.
func (ch *channel) take(r *Run, b []byte) {
	before := len(r.raw)
	for len(b) > 0 {
		part, rest, ended := bytes.Cut(b, []byte{'\n'})
		b = rest
		switch {
		case r.over:
			r.over = !ended
		case len(r.raw)-r.whole+len(part) > ipc.ExtLineMax:
			part = part[:min(len(part), max(0, CutKept-(len(r.raw)-r.whole)))]
			r.raw = append(r.raw, part...)
			r.raw = r.raw[:min(len(r.raw), r.whole+CutKept)]
			ch.endLine(r, lineMark{cut: ipc.CutTooLong})
			r.over = !ended
		default:
			r.raw = append(r.raw, part...)
			if ended {
				ch.endLine(r, lineMark{})
			}
		}
	}
	ch.kept += len(r.raw) - before
}

// endLine makes a line of what stands behind the whole ones. A program that has
// ended is read to its end, so one that ends again and again can bring more than
// is kept: past the longest line above that, its lines are given up and counted.
func (ch *channel) endLine(r *Run, m lineMark) {
	if r.lost > 0 || r.last && ch.kept > ExtChannelBuffer+ipc.ExtLineMax {
		r.raw = r.raw[:r.whole]
		r.lost++
		return
	}
	ch.addLine(r, m)
}

func (ch *channel) addLine(r *Run, m lineMark) {
	r.raw = append(r.raw, '\n')
	r.whole = len(r.raw)
	ch.kept += ExtLineCost
	if m.cut != "" || m.lost > 0 {
		m.line = r.taken + r.lines
		r.marks = append(r.marks, m)
	}
	r.lines++
	if r.told {
		ch.known++
	}
}

// finish follows the last byte of r.
func (ch *channel) finish(r *Run) {
	before := len(r.raw)
	if before > r.whole {
		ch.endLine(r, lineMark{cut: ipc.CutUnfinished})
	}
	if r.lost > 0 {
		ch.addLine(r, lineMark{lost: r.lost})
	}
	ch.kept += len(r.raw) - before
	r.done = true
}

// front is the run whose line is the next to be handed over, nil when there is
// none that may be.
func (ch *channel) front() *Run {
	for len(ch.runs) > 0 {
		r := ch.runs[0]
		if r.lines > 0 && r.told {
			return r
		}
		if r.lines > 0 || !r.done || !r.closed {
			return nil
		}
		ch.runs = ch.runs[1:] // read to its end, and all of it handed over
	}
	return nil
}

// next is how long the first line of r is in raw.
func (r *Run) next() int { return bytes.IndexByte(r.raw, '\n') + 1 }

// message is the first line of r for the warden, and how long it is in raw.
func (r *Run) message() (ipc.Message, int) {
	n := r.next() - 1
	m := ipc.Message{Type: ipc.TypeChannelOut, Service: r.svc, PID: r.pid, Line: string(r.raw[:n])}
	if len(r.marks) > 0 && r.marks[0].line == r.taken {
		m.Cut, m.Lost = r.marks[0].cut, r.marks[0].lost
	}
	return m, n + 1
}

// handed takes the first line of r, of n bytes, away.
func (ch *channel) handed(r *Run, n int) {
	r.raw = r.raw[n:]
	r.whole -= n
	r.lines--
	if len(r.raw) == 0 {
		r.raw = nil // the memory with it
	}
	if len(r.marks) > 0 && r.marks[0].line == r.taken {
		r.marks = r.marks[1:]
	}
	r.taken++
	ch.kept -= n + ExtLineCost
	ch.given++
}

// Has says whether svc has ever had a channel.
func (c *Hub) Has(svc ipc.Service) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.of[svc] != nil
}

// Tell lets the lines of the run pid of svc go to the warden: it has been told
// that the run started, or will be before anything else of it.
func (c *Hub) Tell(svc ipc.Service, pid int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch := c.of[svc]; ch != nil {
		for _, r := range ch.runs {
			if r.pid == pid && !r.told {
				r.told = true
				ch.known += uint64(r.lines)
			}
		}
		c.changed.Broadcast()
	}
}

// Put gives the program of svc a line. It never waits: a line that cannot be
// kept for it is refused.
func (c *Hub) Put(svc ipc.Service, pid int, line string) error {
	switch {
	case len(line) >= ExtChannelBuffer: // it would never have room: a report can be longer than what a program may write
		return logx.Code(fmt.Errorf("the line has %d bytes, more than %d", len(line), ExtChannelBuffer-1), ipc.CodeLineTooLong)
	case line == "" || strings.Contains(line, "\n"):
		return logx.Code(errors.New("not one line"), ipc.CodeBadLine)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var r *Run
	if ch := c.of[svc]; ch != nil && len(ch.runs) > 0 {
		r = ch.runs[len(ch.runs)-1]
	}
	if r == nil || r.closed || pid != 0 && pid != r.pid {
		return logx.Code(fmt.Errorf("no channel is open: %s %s", svc.Kind, svc.Name), ipc.CodeNoChannel)
	}
	if r.bytes+len(line)+1 > ExtChannelBuffer {
		return logx.Code(fmt.Errorf("the program does not read: %d lines wait for it", len(r.waiting)), ipc.CodeChannelFull)
	}
	r.waiting = append(r.waiting, append([]byte(line), '\n'))
	r.bytes += len(line) + 1
	c.changed.Broadcast()
	return nil
}

// feedRun writes the lines for the program, each when it takes the one before.
func (c *Hub) feedRun(r *Run) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		for len(r.waiting) == 0 && !r.closed {
			c.changed.Wait()
		}
		if r.closed {
			return
		}
		b := r.waiting[0]
		c.mu.Unlock()
		_, err := r.in.Write(b)
		c.mu.Lock()
		if err != nil {
			given := c.closeInput(r)
			c.mu.Unlock()
			r.logUnread(given)
			c.mu.Lock()
			return
		}
		if !r.closed {
			r.waiting, r.bytes = r.waiting[1:], r.bytes-len(b)
			r.sayEmptied()
		}
	}
}

func (r *Run) sayEmptied() {
	if len(r.waiting) == 0 && r.emptied != nil {
		close(r.emptied)
		r.emptied = nil
	}
}

// closeInput ends the program's input and returns how many lines for it are
// given up; mu is held.
func (c *Hub) closeInput(r *Run) (unread int) {
	if r.closed {
		return 0
	}
	r.closed = true
	unread = len(r.waiting)
	r.waiting, r.bytes = nil, 0
	r.sayEmptied()
	r.in.Close()
	c.changed.Broadcast()
	return unread
}

func (r *Run) logUnread(lines int) {
	if lines > 0 {
		r.log.Info("channel.unread", "The program reads its channel no more; lines for it are given up.", "pid", r.pid, "lines", lines)
	}
}

// InputWritten is closed once every line taken for r so far is in its input, or
// can no longer be; nil when that is so already.
func (c *Hub) InputWritten(r *Run) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(r.waiting) == 0 {
		return nil
	}
	if r.emptied == nil {
		r.emptied = make(chan struct{})
	}
	return r.emptied
}

// End follows the end of the program r: both pipes are closed when it returns, and
// all it wrote is kept. What still holds its output after wait is not waited for.
func (c *Hub) End(r *Run, wait time.Duration) {
	c.mu.Lock()
	r.last = true
	unread := c.closeInput(r)
	c.changed.Broadcast()
	c.mu.Unlock()
	r.logUnread(unread)
	t := c.os.NewTimer(wait)
	defer t.Stop()
	select {
	case <-r.read:
	case <-t.C():
		r.out.Close()
		<-r.read
	}
}

// Unsent are the services with lines that no warden has taken, and how many; what
// was given up before counts with them.
func (c *Hub) Unsent() map[ipc.Service]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[ipc.Service]int{}
	for svc, ch := range c.of {
		for _, r := range ch.runs {
			n := r.lines
			for _, m := range r.marks {
				if m.lost > 0 {
					n += m.lost - 1
				}
			}
			if n > 0 {
				out[svc] += n
			}
		}
	}
	return out
}
