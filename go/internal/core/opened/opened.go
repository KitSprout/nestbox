// Package opened is what the warden knows of the sessions that nestbox itself
// opened in Claude Code's background: which process each is, and which are being
// opened. No service is above such a session, and nothing in its command line names
// it, so its hooks and its tools are nestbox's by this table alone.
package opened

import (
	"sync"
	"time"

	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// Request asks for a session of a folder.
type Request struct {
	Folder string // the short name; the entry's for one of the entry
	// Words are put behind the address in the title, cut to the length of a
	// title's first words; "" leaves the address alone.
	Words string
	// Line, where given, is the session's first prompt; began is when the opening is
	// recorded. Without one the session is idle until something begins a turn there.
	Line func(began time.Time) string
	// Named, where given, is told how the session will be named, in the transaction
	// that records that it is being opened; its error calls the opening off.
	Named func(tx *store.Tx, n Name, began time.Time) error
}

// NotDue is the code of the error by which who asked for a session calls its opening off.
const NotDue = "not_due"

// Kind is the word that the records of the sessions have for one that nestbox opened.
const Kind = "background"

// Name is how a session is named before it is there.
type Name struct {
	Seq            int
	Address, Title string
}

// Book is the module that keeps the sessions' records.
type Book interface {
	// Name gives a folder's next session its number, address and title.
	Name(tx *store.Tx, folder, words string) (Name, error)
	// Record records the session that got name, which the Claude Code version claude runs.
	Record(tx *store.Tx, s Session, name Name, claude string, at time.Time) error
}

// Session is a session that nestbox opened, by its process. Start and Run name the
// start of it: another process that is given the same id later is not the session.
type Session struct {
	ID, Folder string
	Address    string
	Seq        int
	PID        int
	Start      time.Time
	Run        string
	// Nestbox is the nestbox version whose plugin it loaded.
	Nestbox string
}

// Ended tells that the process of a session is gone, Archived that the session was
// archived in the app. ID is "" for one that could not be opened.
type Ended struct {
	ID, Address string
	Archived    bool
}

// Table is read by the socket's connections and written by the loop. A nil one is
// empty.
type Table struct {
	mu       sync.Mutex
	sessions map[int]Session   // by process id
	opening  map[string]string // by the session's address, the folder's path
	changed  chan struct{}     // closed at the next change
}

// NewTable returns an empty table.
func NewTable() *Table {
	return &Table{sessions: map[int]Session{}, opening: map[string]string{}, changed: make(chan struct{})}
}

func (t *Table) change(do func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	do()
	close(t.changed)
	t.changed = make(chan struct{})
}

// Begin says that a session is being opened in the folder at dir, a real path.
func (t *Table) Begin(address, dir string) { t.change(func() { t.opening[address] = dir }) }

// GiveUp says that a session that was being opened is not waited for any more.
func (t *Table) GiveUp(address string) { t.change(func() { delete(t.opening, address) }) }

// Known says which process a session is.
func (t *Table) Known(s Session) {
	t.change(func() {
		delete(t.opening, s.Address)
		t.sessions[s.PID] = s
	})
}

// Gone takes a session out.
func (t *Table) Gone(s Session) {
	t.change(func() {
		if t.sessions[s.PID].ID == s.ID {
			delete(t.sessions, s.PID)
		}
	})
}

// Has reports whether the session of that id is one that runs.
func (t *Table) Has(id string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.sessions {
		if s.ID == id {
			return true
		}
	}
	return false
}

// All are the sessions that run, in no order.
func (t *Table) All() []Session {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Session
	for _, s := range t.sessions {
		out = append(out, s)
	}
	return out
}

// Of is the session that the process pid is, by the start and the name of the start
// of that process; run may be "" where it is not known.
func (t *Table) Of(pid int, start time.Time, run string) (Session, bool) {
	if t == nil {
		return Session{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.sessions[pid]
	if !ok || start.IsZero() && run == "" || !(proc.Info{Start: start, Run: run}).Is(s.Start, s.Run) {
		return Session{}, false
	}
	return s, true
}

// BeingOpened are the addresses of the sessions that are being opened, in no order.
func (t *Table) BeingOpened() (out []string) {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for address := range t.opening {
		out = append(out, address)
	}
	return out
}

// Opening reports whether a session is being opened, in the folder at dir where that
// is not "". changed is closed once the table is another one; it is to be asked for
// before what is waited for is looked up.
func (t *Table) Opening(dir string) (opening bool, changed <-chan struct{}) {
	if t == nil {
		return false, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, d := range t.opening {
		opening = opening || dir == "" || d == dir
	}
	return opening, t.changed
}
