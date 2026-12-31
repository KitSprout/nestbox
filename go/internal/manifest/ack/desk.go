package ack

// Desk knows what is with the extensions and waits for their word: things by the
// extension that has them and their ids, whatever carries them and the word. The first
// word on a thing counts. O is how the one who hands over reads a word.
type Desk[O any] struct {
	with map[with]*waiting[O]
	last map[string]string // the id that each extension said something of last
}

type with struct{ extension, id string }

type waiting[O any] struct{ took func(O) error } // nil once it was called

// NewDesk is a desk with nothing on it.
func NewDesk[O any]() *Desk[O] {
	return &Desk[O]{with: map[with]*waiting[O]{}, last: map[string]string{}}
}

// Give notes that the extension has the thing of the id. took gets the word on it, once.
func (d *Desk[O]) Give(extension, id string, took func(O) error) {
	d.with[with{extension, id}] = &waiting[O]{took}
}

// End is that nothing waits for the word on it any more, as when its program has ended;
// o counts where the extension had said nothing before.
func (d *Desk[O]) End(extension, id string, o O) {
	at := with{extension, id}
	w := d.with[at]
	if delete(d.with, at); w != nil {
		_ = w.say(o) // whoever hands over tries it again
	}
}

// Drop takes the thing back without a word: it counts as never given.
func (d *Desk[O]) Drop(extension, id string) { delete(d.with, with{extension, id}) }

// Has says whether the thing waits for the extension's word.
func (d *Desk[O]) Has(extension, id string) bool {
	w := d.with[with{extension, id}]
	return w != nil && w.took != nil
}

// say gives the word on, once; one that could not be kept does not count.
func (w *waiting[O]) say(o O) error {
	took := w.took
	if took == nil {
		return nil
	}
	err := took(o)
	if err == nil {
		w.took = nil
	}
	return err
}

// Said takes what the extension says of the thing by a request. A request whose answer was
// lost can be made again: the word on what it said something of last is known, and changes
// nothing. That on something that waits for none, or is with another, is not known. The
// error says that the word could not be kept, and does not count.
func (d *Desk[O]) Said(extension, id string, o O) (known bool, err error) {
	w := d.with[with{extension, id}]
	if w == nil {
		return d.last[extension] == id, nil
	}
	if err := w.say(o); err != nil {
		return true, err
	}
	d.last[extension] = id
	return true, nil
}
