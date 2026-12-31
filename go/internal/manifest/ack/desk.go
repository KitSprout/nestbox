package ack

// Desk knows what is with the extensions and waits for their word: things by the
// extension that has them and their ids, whatever carries them and the word. The first
// word on a thing counts. O is how the one who hands over reads a word.
type Desk[O any] struct {
	with map[with]*waiting[O]
	last map[string]string // the id that each extension said something of last
}

type with struct{ extension, id string }

type waiting[O any] struct{ took func(O) } // nil once it was called

// NewDesk is a desk with nothing on it.
func NewDesk[O any]() *Desk[O] {
	return &Desk[O]{with: map[with]*waiting[O]{}, last: map[string]string{}}
}

// Give notes that the extension has the thing of the id. took gets the word on it, once.
func (d *Desk[O]) Give(extension, id string, took func(O)) {
	d.with[with{extension, id}] = &waiting[O]{took}
}

// End is that nothing waits for the word on it any more, as when its program has ended;
// o counts where the extension had said nothing before.
func (d *Desk[O]) End(extension, id string, o O) {
	at := with{extension, id}
	w := d.with[at]
	if delete(d.with, at); w != nil {
		w.say(o)
	}
}

func (w *waiting[O]) say(o O) {
	if took := w.took; took != nil {
		w.took = nil
		took(o)
	}
}

// Said takes what the extension says of the thing by a request. A request whose answer was
// lost can be made again: the word on what it said something of last is known, and changes
// nothing. That on something that waits for none, or is with another, is not known.
func (d *Desk[O]) Said(extension, id string, o O) (known bool) {
	w := d.with[with{extension, id}]
	if w == nil {
		return d.last[extension] == id
	}
	d.last[extension] = id
	w.say(o)
	return true
}
