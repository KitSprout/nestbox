package decl

import "strings"

// DeliveryWay is one way in which the inbox's messages come into a session, as
// an item of a delivery list names it. The code that plans, the menus and the
// checks read what is said here; how a way brings a message in is code of its
// own.
type DeliveryWay struct {
	Name  string // the word in the settings
	Label string // the word in the menus
	Doc   string // when a message comes in by it, in one sentence
	// Asked is what it does, in a few words to the session that asks by its tool for its
	// messages to come in by it.
	Asked string
	// Statement is the sentence that a change is confirmed with. {Who} and {who}
	// are the messages in words, at a sentence's start or inside it, {session}
	// is the session they come into and {when} the item's time.
	Statement string
	// New is the same for an item that opens a new session, with {folder} for
	// the folder; "" for a way that opens none.
	New string
	// Turn says that nestbox begins a turn for it, by a line of its own.
	Turn bool
	// Alone says that it acts without the user.
	Alone bool
	// Fields are the fields of an item that it takes beside those that say which
	// messages the item is for.
	Fields []WayField
}

// WayField is a field of a delivery item that a way takes.
type WayField struct {
	Name     string // as the item has it
	Row      string // its row in the menu; "" where the menu has none for the way
	Required bool
}

// Takes finds a field the way takes by its name.
func (w DeliveryWay) Takes(name string) (WayField, bool) {
	for _, f := range w.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return WayField{}, false
}

func (c *checker) deliveryWay(w DeliveryWay) {
	bad := func(what string) { c.bad("delivery way %q: %s", w.Name, what) }
	if !oneSentence(w.Doc) {
		bad("the description must be one sentence starting with a capital letter")
	}
	if w.Label == "" {
		bad("no label for the menus")
	}
	if w.Asked == "" {
		bad("not said to the session that asks for it what it does")
	}
	if !strings.HasSuffix(w.Statement, ".") || w.New != "" && !strings.HasSuffix(w.New, ".") {
		bad("what a change is confirmed with must be a sentence")
	}
	if w.Alone && !w.Turn {
		bad("what acts without the user begins a turn")
	}
	seen := map[string]bool{}
	for _, f := range w.Fields {
		if !wordName.form.MatchString(f.Name) || seen[f.Name] {
			bad("a field without a lowercase name of its own: " + f.Name)
		}
		seen[f.Name] = true
	}
}
