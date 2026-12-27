package sessions

import (
	"nestbox/internal/sessions/activity"
	"testing"

	"nestbox/internal/decl"
)

// The sessions table writes the activity in words a person reads: a turn in
// progress is "working", not the record's "turn".
func TestTheSessionsTableWritesTheActivityInWords(t *testing.T) {
	t.Parallel()
	d := decl.New(Name)
	New().Declare(d)
	for _, c := range d.Commands() {
		if c.Name != "sessions" {
			continue
		}
		for _, col := range c.List.Columns {
			if col.Head == "STATE" && col.Words[activity.Turn] == "working" && col.Words[activity.Waiting] == "waiting for you" {
				return
			}
		}
	}
	t.Fatal("the activity column writes no words")
}

// An active session whose activity is not known, as while its folder's
// service is not running, reads "unknown" in STATE, never an empty cell.
func TestAnActiveSessionWithoutAnActivityReadsUnknownInTheTable(t *testing.T) {
	t.Parallel()
	d := decl.New(Name)
	New().Declare(d)
	for _, c := range d.Commands() {
		if c.Name != "sessions" {
			continue
		}
		for _, col := range c.List.Columns {
			if col.Head == "STATE" {
				if col.Else != "state" || col.Words[stateActive] != activity.Unknown {
					t.Errorf("an active session without an activity reads %q", col.Words[stateActive])
				}
				return
			}
		}
	}
	t.Fatal("no STATE column")
}
