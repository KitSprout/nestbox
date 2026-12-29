// Package items holds the delivery items: the ordered lists that say which of
// the inbox's messages come into which session, by which way and when. It
// declares the ways, reads an item as it stands in a settings file, tells which
// messages it is for and which items can never decide, and puts one in words.
// It knows no settings, no table and no clock; whoever asks brings the message
// in the values of Message.
package items

import "nestbox/internal/decl"

// The ways, by the word an item has.
const (
	Manual    = "manual"
	NextTurn  = "next_turn"
	Automatic = "automatic"
	Scheduled = "scheduled"
	AskFirst  = "ask_first"
)

// The fields of an item.
const (
	fieldFrom    = "from"
	fieldTo      = "to"
	fieldKind    = "kind"
	fieldLabel   = "label"
	fieldWay     = "way"
	fieldContent = "content"
	fieldTiming  = "timing"
	fieldSession = "session"
)

// The rows of the menu for the fields that not every way takes.
const (
	rowTiming  = "Delivery timing"
	rowSession = "Session"
	rowContent = "Content"
)

// Ways are the declared ways, in the order the menus offer them.
var Ways = []decl.DeliveryWay{
	{Name: Manual, Label: "Manual",
		Doc:       "The message waits in the inbox until a session asks for it.",
		Asked:     "they wait until they are asked for",
		Statement: "{Who} wait in the inbox until you ask for them.",
		Fields:    []decl.WayField{{Name: fieldSession}}},
	{Name: NextTurn, Label: "Next turn",
		Doc:       "The message comes in at the user's next turn in its session.",
		Asked:     "with the user's next message here",
		Statement: "{Who} come into {session} with your next message there.",
		Fields:    []decl.WayField{{Name: fieldSession, Row: rowSession}, {Name: fieldContent, Row: rowContent}}},
	{Name: Automatic, Label: "Automatic", Turn: true, Alone: true,
		Doc:       "The message comes in at its arrival, in a turn that nestbox begins or in the one that runs.",
		Asked:     "as they arrive, each time a turn that spends usage",
		Statement: "{Who} start a turn in {session} as soon as they arrive.",
		New:       "{Who} each open a new session in {folder} as soon as they arrive.",
		Fields:    []decl.WayField{{Name: fieldSession, Row: rowSession}, {Name: fieldContent, Row: rowContent}}},
	{Name: Scheduled, Label: "Scheduled", Turn: true, Alone: true,
		Doc:       "What has gathered comes in together at the item's time.",
		Asked:     "together at the times of timing, each time a turn that spends usage",
		Statement: "{Who} start a turn in {session} {when}.",
		New:       "{Who} open a new session in {folder} {when}.",
		Fields: []decl.WayField{{Name: fieldTiming, Row: rowTiming, Required: true}, {Name: fieldSession, Row: rowSession},
			{Name: fieldContent, Row: rowContent}}},
	{Name: AskFirst, Label: "Ask first", Turn: true,
		Doc:       "The session asks the user first, as soon as it is idle.",
		Asked:     "the user is asked here first",
		Statement: "{session} asks you before {who} come in.",
		Fields:    []decl.WayField{{Name: fieldSession, Row: rowSession}}},
}

// WayOf is the declared way of the name; ok is false for a word that names none.
func WayOf(name string) (way decl.DeliveryWay, ok bool) {
	for _, w := range Ways {
		if w.Name == name {
			return w, true
		}
	}
	return decl.DeliveryWay{}, false
}
