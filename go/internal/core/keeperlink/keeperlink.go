// Package keeperlink is the warden's side of its link to the keeper, apart
// from what the warden makes of the keeper's messages: the connection that
// carries the frames, the numbering of requests and the answers waited for,
// the health check's state, and the comparison of desired states. It holds
// no state of the warden's loop beyond its own and knows no module.
package keeperlink

import (
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	"nestbox/internal/ipc"
)

// Sender sends one message to the keeper.
type Sender interface {
	Send(m ipc.Message) error
}

// Conn is the real connection: frames on the socket the warden inherited,
// read on a goroutine of its own.
type Conn struct {
	mu sync.Mutex
	rw io.ReadWriter
}

// NewConn starts reading rw: each message of a known type goes to deliver,
// and a read that fails other than at the end of the connection to failed,
// once; both are called on the reading goroutine.
func NewConn(rw io.ReadWriter, deliver func(ipc.Message), failed func(error)) *Conn {
	c := &Conn{rw: rw}
	go func() {
		for {
			m, err := ipc.ReadMessage(rw)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					failed(err)
				}
				return
			}
			if ipc.Known(m.Type) {
				deliver(m)
			}
		}
	}()
	return c
}

// Send writes one message as a frame.
func (c *Conn) Send(m ipc.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ipc.WriteMessage(c.rw, m)
}

// Link numbers the warden's requests and keeps the answers it waits for.
type Link struct {
	to      Sender
	next    int
	pending map[string]func(ipc.Message) // by message id
}

// New returns a link that sends with to.
func New(to Sender) *Link { return &Link{to: to, pending: map[string]func(ipc.Message){}} }

// Send gives m its id and protocol version and sends it; done, when not nil,
// gets the keeper's answer (ack or output), or an ack with the error when the
// message could not be sent, which Send also returns.
func (l *Link) Send(m ipc.Message, done func(ipc.Message)) error {
	l.next++
	m.ID = "w" + strconv.Itoa(l.next)
	m.V = ipc.ProtocolVersion
	if done != nil {
		l.pending[m.ID] = done
	}
	if err := l.to.Send(m); err != nil {
		delete(l.pending, m.ID)
		if done != nil {
			done(ipc.Message{Type: ipc.TypeAck, ID: m.ID, Code: ipc.CodeNotSent, Error: err.Error()})
		}
		return err
	}
	return nil
}

// Answer hands an ack or output to the request waiting for it; it reports
// whether one was.
func (l *Link) Answer(m ipc.Message) bool {
	done := l.pending[m.ID]
	if done == nil {
		return false
	}
	delete(l.pending, m.ID)
	done(m)
	return true
}

// Health is the state of the health check: a request still unanswered at
// the next one makes the keeper unresponsive; once the folders are idle it
// is sent SIGTERM, once.
type Health struct {
	out          bool // a health request is unanswered
	unresponsive bool
	termSent     bool
}

// Check is the turn of the health check, before its request goes out: it
// reports whether the keeper has just become unresponsive.
func (h *Health) Check() (becameUnresponsive bool) {
	becameUnresponsive = h.out && !h.unresponsive
	if becameUnresponsive {
		h.unresponsive = true
	}
	h.out = true
	return becameUnresponsive
}

// Responsive notes that the keeper answered (a hello or a health reply); it
// reports whether the keeper was unresponsive until now.
func (h *Health) Responsive() (wasUnresponsive bool) {
	wasUnresponsive = h.unresponsive
	h.unresponsive, h.termSent = false, false
	return wasUnresponsive
}

// HealthAnswered notes the answer to a health request only.
func (h *Health) HealthAnswered() { h.out = false }

// Terminate reports whether to send SIGTERM now: the keeper is unresponsive,
// the folders whose services end with it idle, and none was sent since it stopped answering.
func (h *Health) Terminate(allIdle bool) bool {
	if h.unresponsive && !h.termSent && allIdle {
		h.termSent = true
		return true
	}
	return false
}

// Unresponsive reports whether the keeper does not answer.
func (h *Health) Unresponsive() bool { return h.unresponsive }

// SameState reports whether two set_state messages say the same: the same
// specs by id, the same services turned off, the same holds.
func SameState(a, b ipc.Message) bool {
	if len(a.Specs) != len(b.Specs) || !slices.Equal(a.Disabled, b.Disabled) || !slices.Equal(a.Holds, b.Holds) {
		return false
	}
	for i := range a.Specs {
		if a.Specs[i].SpecID != b.Specs[i].SpecID || a.Specs[i].Service != b.Specs[i].Service {
			return false
		}
	}
	return true
}

// SortedEnv is env sorted by name with one entry per name, the last one
// given (as a process sees it), so a spec's id does not depend on the order
// the variables were given in.
func SortedEnv(env []string) []string {
	last := map[string]string{}
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		last[name] = kv
	}
	out := make([]string, 0, len(last))
	for _, kv := range last {
		out = append(out, kv)
	}
	slices.SortFunc(out, func(a, b string) int {
		an, _, _ := strings.Cut(a, "=")
		bn, _, _ := strings.Cut(b, "=")
		return strings.Compare(an, bn)
	})
	return out
}

// Lines gathers the lines of channels that come one after the other for the loop, which
// takes them as one message: no more of them come than the warden's word allows
// (ipc.ExtChannelWindow). Any other message between them keeps its place.
type Lines struct {
	mu   sync.Mutex
	open *Batch
}

// Batch are lines that came one after the other.
type Batch struct{ list []ipc.Message }

// Add takes m into account. The batch, where there is one, is a new one that is to be
// brought to the loop.
func (l *Lines) Add(m ipc.Message) *Batch {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case m.Type != ipc.TypeChannelOut:
		l.open = nil
		return nil
	case l.open != nil:
		l.open.list = append(l.open.list, m)
		return nil
	}
	l.open = &Batch{list: []ipc.Message{m}}
	return l.open
}

// Take is what is in the batch; what comes from then on goes into another.
func (l *Lines) Take(b *Batch) []ipc.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open == b {
		l.open = nil
	}
	return b.list
}
