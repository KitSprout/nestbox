package reports

import (
	"crypto/rand"
	"encoding/hex"

	"nestbox/internal/extension"
	"nestbox/internal/manifest/ack"
)

// handing is a report that is with an extension, whose program runs.
type handing struct {
	name  string
	ended func(extension.Outcome) // nil once it was called
}

// desk knows the reports that are with the extensions, by their ids, and which each
// acknowledged last by a request of its own.
type desk struct {
	with map[string]*handing
	last map[string]string
}

func (d desk) give(id, name string, ended func(extension.Outcome)) {
	d.with[id] = &handing{name, ended}
}

// end is the end of the program, whose exit code counts where the extension had not said
// anything before.
func (d desk) end(id string, o extension.Outcome) {
	h := d.with[id]
	delete(d.with, id)
	h.end(o)
}

func (h *handing) end(o extension.Outcome) {
	if f := h.ended; f != nil {
		h.ended = nil
		f(o)
	}
}

// acknowledged takes what the extension name says of a report. Its first word counts, so
// that a request whose answer was lost can be made again; the word on a report that waits
// for none any more, or on another's, is not known.
func (d desk) acknowledged(name, id string, said ack.Said) (known bool) {
	h, open := d.with[id]
	if !open || h.name != name {
		return d.last[name] == id
	}
	d.last[name] = id
	h.end(extension.OutcomeOf(said))
	return true
}

// newID is the id of a report: each one made has its own.
func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b) // it never fails
	return "rep-" + hex.EncodeToString(b)
}
