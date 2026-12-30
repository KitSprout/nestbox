package reach

import (
	"context"
)

// Nowhere is the way into the sessions of a folder that no Way has: nothing reaches them.
type Nowhere struct{}

func (Nowhere) Has(string) bool                     { return true }
func (Nowhere) Read(context.Context) (State, error) { return nil, nil }
func (Nowhere) Reading(State) func(Session) Here {
	return func(Session) Here { return Here{Can: func(Ask) Answer { return Answer{Why: NoWay} }} }
}
func (Nowhere) Closed(string) bool               { return false }
func (Nowhere) Opens() bool                      { return true }
func (Nowhere) Limited(string) bool              { return false }
func (Nowhere) Begin(Begin, func(error)) bool    { return false }
func (Nowhere) Missed(Missed)                    {}
func (Nowhere) Mode(_, word string) Mode         { return Mode{Word: word} }
func (Nowhere) Begins(Session) (now, later bool) { return false, false }
func (Nowhere) LetsOthersIn(string) bool         { return false }
func (Nowhere) Text(Words) string                { return "" }
func (Nowhere) Says(Why) string                  { return "nothing reaches the sessions of this folder" }

// Nobody is the inbox of a program without one.
type Nobody struct{}

func (Nobody) Asked(string) bool      { return false }
func (Nobody) Began(Turn)             {}
func (Nobody) Ended(End)              {}
func (Nobody) Boxed(Box) bool         { return false }
func (Nobody) Answered(Answered)      {}
func (Nobody) Give(Moment) Gift       { return Gift{} }
func (Nobody) Arrived(string, string) {}
func (Nobody) Show(Place) Shown       { return Shown{} }
func (Nobody) Seen(string, string)    {}
func (Nobody) Look()                  {}
