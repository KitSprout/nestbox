package channel

import (
	"errors"
	"net"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

// wardenFlushWait bounds the wait for what was said last to be written before the
// warden is ended, on the real clock.
const wardenFlushWait = time.Second

// Link is the way to one warden. As long as no service has a channel, the
// keeper's loop writes its messages itself. Then a goroutine writes everything,
// messages in their order and between them the programs' lines, since a warden
// that does not read would hold up whoever writes. Its fields are guarded by
// Hub.mu.
type Link struct {
	conn  net.Conn
	queue []queued
	open  bool // the warden takes lines
	// queuedOnly: but only the lines in queue, at its hello and before its end.
	queuedOnly bool
	writing    bool
	closed     bool
	broken     error
	// ahead are the lines of each channel that the warden has not said it dealt with.
	ahead map[*channel]*ahead
	ended chan struct{} // its goroutine has ended
}

// queued is a message, or the lines of a channel that go before the next one.
type queued struct {
	m      ipc.Message
	unsent []ipc.Record // what Cut returns if it was not written
	lines  *channel
	upTo   uint64 // of lines, until so many were given
}

// ahead are the sizes of the lines on their way, the oldest first.
type ahead struct {
	sizes []int
	bytes int
}

// room says whether the next line of ch may be on its way too.
func (l *Link) room(ch *channel) bool {
	a := l.ahead[ch]
	return a == nil || len(a.sizes) == 0 || len(a.sizes) < ipc.ExtChannelWindow && a.bytes+ch.front().next() <= ipc.ExtWindowBytes
}

// goes counts a line of ch, of n bytes, as on its way.
func (l *Link) goes(ch *channel, n int) {
	a := l.ahead[ch]
	if a == nil {
		a = &ahead{}
		l.ahead[ch] = a
	}
	a.sizes, a.bytes = append(a.sizes, n), a.bytes+n
}

// Taken takes the warden's word that it has dealt with so many more lines of svc; l is nil
// where it came from one that is gone.
func (c *Hub) Taken(l *Link, svc ipc.Service, lines int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l == nil || l.ahead[c.of[svc]] == nil {
		return
	}
	a := l.ahead[c.of[svc]]
	for lines = min(lines, len(a.sizes)); lines > 0; lines-- {
		a.bytes -= a.sizes[0]
		a.sizes = a.sizes[1:]
	}
	c.changed.Broadcast()
}

func (c *Hub) Link(conn net.Conn) *Link {
	l := &Link{conn: conn, ended: make(chan struct{}), ahead: map[*channel]*ahead{}}
	go c.pump(l)
	return l
}

// Say sends the warden a message. Where it is not written by the time Say
// returns, unsent is what Cut returns if it never is.
func (c *Hub) Say(l *Link, m ipc.Message, unsent ...ipc.Record) error {
	c.mu.Lock()
	if l.broken != nil || c.used {
		defer c.mu.Unlock()
		l.queue = append(l.queue, queued{m: m, unsent: unsent})
		c.changed.Broadcast()
		return l.broken
	}
	l.writing = true
	c.mu.Unlock()
	err := ipc.WriteMessage(l.conn, m)
	c.mu.Lock()
	defer c.mu.Unlock()
	l.writing = false
	c.changed.Broadcast()
	return err
}

// LinesFirst puts the lines that svc has for the warden now before whatever is
// said next.
func (c *Hub) LinesFirst(l *Link, svc ipc.Service) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch := c.of[svc]; ch != nil {
		c.queueLines(l, ch, ch.known)
	}
}

func (c *Hub) queueLines(l *Link, ch *channel, upTo uint64) {
	if upTo > ch.given {
		l.queue = append(l.queue, queued{lines: ch, upTo: upTo})
		c.changed.Broadcast()
	}
}

// Greet begins what a warden is told at its hello: the lines of runs that have
// ended go before what is said next. The others wait for OpenLines.
func (c *Hub) Greet(l *Link) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l.open, l.queuedOnly = true, true
	for _, ch := range c.turn {
		upTo := ch.given
		for _, r := range ch.runs {
			if !r.told || !r.last || !r.done {
				break
			}
			upTo += uint64(r.lines)
		}
		c.queueLines(l, ch, upTo)
	}
}

// OpenLines lets every line go to a warden that was greeted.
func (c *Hub) OpenLines(l *Link) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l.queuedOnly = false
	c.changed.Broadcast()
}

// LastWords waits until the warden, which is about to be ended, has what was said
// to it, withLines also the lines so far; no line goes to it afterwards.
func (c *Hub) LastWords(l *Link, withLines bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.used {
		return
	}
	l.open, l.queuedOnly = l.open && withLines, true
	for _, ch := range c.turn {
		if l.open {
			c.queueLines(l, ch, ch.known)
		}
	}
	over, stop := false, make(chan struct{})
	defer close(stop)
	t := c.os.NewTimer(wardenFlushWait)
	defer t.Stop()
	go func() {
		select {
		case <-t.C():
			c.mu.Lock()
			over = true
			c.changed.Broadcast()
			c.mu.Unlock()
		case <-stop:
		}
	}()
	c.changed.Broadcast()
	for (len(l.queue) > 0 || l.writing) && l.broken == nil && !over {
		c.changed.Wait()
	}
	l.open = false
}

// Cut closes the connection. Nothing is written to it afterwards, so a line whose
// write it broke off is there for the next warden. It returns what the messages
// were to be noted as that were not written.
func (c *Hub) Cut(l *Link) (unsent []ipc.Record) {
	c.mu.Lock()
	l.closed = true
	c.changed.Broadcast()
	c.mu.Unlock()
	l.conn.Close()
	<-l.ended
	for _, q := range l.queue {
		unsent = append(unsent, q.unsent...)
	}
	return unsent
}

// pump writes to the warden what the loop does not write itself.
func (c *Hub) pump(l *Link) {
	defer close(l.ended)
	c.mu.Lock()
	defer c.mu.Unlock()
	for !l.closed && l.broken == nil {
		var q queued
		ok := false
		if !l.writing {
			q, ok = c.due(l)
		}
		if !ok {
			c.changed.Wait()
			continue
		}
		ch, m := q.lines, q.m
		var r *Run
		size := 0
		if ch != nil {
			r = ch.front()
			m, size = r.message()
			m.Held, ch.waited = ch.waited, false
			l.goes(ch, size)
		}
		l.writing = true
		c.mu.Unlock()
		err := ipc.WriteMessage(l.conn, m)
		c.mu.Lock()
		l.writing = false
		var netErr *net.OpError
		if errors.As(err, &netErr) {
			l.broken = err // some of it may be written: nothing can follow
			if ch == nil {
				l.queue = append([]queued{q}, l.queue...)
			}
		}
		if err != nil {
			c.mu.Unlock()
			c.log.WarnErr("warden.write", logx.Code(err, "warden_write_failed"), "Writing to the warden failed.", "type", m.Type)
			c.mu.Lock()
		}
		if ch != nil && l.broken == nil {
			ch.handed(r, size)
		}
		c.changed.Broadcast()
	}
}

// due is what is written next: a message, or a line of a channel. What is said waits for no
// word of the warden's, nor do the lines that go before it: they are no more than is kept.
// Only the lines of a run that goes on wait for it.
func (c *Hub) due(l *Link) (queued, bool) {
	for len(l.queue) > 0 {
		q := l.queue[0]
		if q.lines == nil {
			l.queue = l.queue[1:]
			return q, true
		}
		if l.open && q.lines.given < q.upTo && q.lines.front() != nil {
			return q, true
		}
		l.queue = l.queue[1:]
		c.changed.Broadcast() // LastWords waits for an empty queue
	}
	if l.open && !l.queuedOnly {
		for i, ch := range c.turn {
			if ch.front() != nil && l.room(ch) {
				c.turn = append(append(c.turn[:i:i], c.turn[i+1:]...), ch)
				return queued{lines: ch}, true
			}
		}
	}
	return queued{}, false
}
