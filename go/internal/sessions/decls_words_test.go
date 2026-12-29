package sessions

import (
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/sessions/activity"
)

// What a session does has one word everywhere: the table writes what the answer has. Only
// an active session without an activity, one opened by hand, has an empty cell.
func TestTheSessionsTableWritesTheWordsOfTheAnswer(t *testing.T) {
	t.Parallel()
	d := decl.New(Name)
	New().Declare(d)
	n := 0
	for _, c := range d.Commands() {
		for _, col := range c.List.Columns {
			if col.Head != "STATE" {
				continue
			}
			n++
			for _, does := range []string{activity.Working, activity.Waiting, activity.Background, activity.Idle, activity.Unknown, stateEnded, stateArchived, stateFolderRemoved} {
				if w, ok := col.Words[does]; ok {
					t.Errorf("nestbox %s writes %s as %q", c.Name, does, w)
				}
			}
			if w, ok := col.Words[stateActive]; col.Else != "state" || c.Name == "sessions" && (!ok || w != "") {
				t.Errorf("nestbox %s: an active session without an activity reads %q", c.Name, w)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d STATE columns", n)
	}
}
