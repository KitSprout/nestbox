package opened

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)

func TestASessionIsKnownByItsProcessAndTheStartOfIt(t *testing.T) {
	t.Parallel()
	tab := NewTable()
	a := Session{ID: "a", Folder: "web", Address: "box/web/1", PID: 70, Start: t0, Run: "boot 5", Nestbox: "1.0.0"}
	tab.Known(a)
	for _, c := range []struct {
		name  string
		pid   int
		start time.Time
		run   string
		want  bool
	}{
		{"it", 70, t0, "boot 5", true},
		{"it, the clock set since", 70, t0.Add(time.Hour), "boot 5", true},
		{"read by its start alone", 70, t0, "", true},
		{"another start of that id", 70, t0, "boot 9", false},
		{"another time and no name", 70, t0.Add(time.Minute), "", false},
		{"nothing known of the start", 70, time.Time{}, "", false},
		{"another process", 71, t0, "boot 5", false},
	} {
		if s, ok := tab.Of(c.pid, c.start, c.run); ok != c.want || ok && s != a {
			t.Errorf("%s: %+v %v", c.name, s, ok)
		}
	}
	// One that has the process id since is not taken out with it.
	b := Session{ID: "b", PID: 70, Start: t0.Add(time.Hour), Run: "boot 9"}
	tab.Known(b)
	tab.Gone(a)
	if !tab.Has("b") || tab.Has("a") {
		t.Error("the later session went with the earlier one")
	}
	tab.Gone(b)
	if tab.Has("b") || len(tab.Nestboxes()) != 0 {
		t.Error("a session that is gone is there")
	}
	var none *Table
	if _, ok := none.Of(70, t0, "boot 5"); ok || none.Has("a") || none.Nestboxes() != nil {
		t.Error("no table has a session")
	}
}

func TestWhoWaitsForAnOpeningHearsOfEachChange(t *testing.T) {
	t.Parallel()
	tab := NewTable()
	told := func(changed <-chan struct{}) bool {
		select {
		case <-changed:
			return true
		default:
			return false
		}
	}
	tab.Begin("box/web/1", "/p/web")
	tab.Begin("box/docs/1", "/p/docs")
	here, changed := tab.Opening("/p/web")
	if other, _ := tab.Opening("/p/blog"); !here || other || told(changed) {
		t.Fatalf("opening in web %v, in blog %v", here, other)
	}
	tab.Known(Session{ID: "a", Address: "box/web/1", PID: 70, Start: t0})
	if here, _ = tab.Opening("/p/web"); here || !told(changed) {
		t.Error("a session that is known is still being opened, or nobody was told")
	}
	any, changed := tab.Opening("")
	tab.GiveUp("box/docs/1")
	if left, _ := tab.Opening(""); !any || left || !told(changed) {
		t.Error("an opening that was given up goes on")
	}
}
