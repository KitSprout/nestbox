package nestbox

import (
	"reflect"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// An update to a release that waited was asked for, and then an
// install brought that release.
func TestWhatTheVersionBeforeLeftOfAWaitingReleaseIsClosed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, asked, before string
		forced              string
		atOnce              bool
	}{
		{"not readable", `{"now":`, `{"by":5}`, "", false},
		{"asked", `{"now":true}`, "", "1.1.0", true},
		{"asked, and could wait", `{"no_trial":true}`, "", "1.1.0", false},
	} {
		e := newEnv(t, setup{version: "1.1.0", update: "nestbox = \"off\"\n"})
		i := info("1.1.0", "1.1.0", "1.0.0")
		e.m.conversionFound(&choice.Conversion{Target: releases.Contents{Release: releases.Release{Version: "1.1.0"}, Info: &i}}, false)
		err := e.w.c.Tx(func(tx *store.Tx) error {
			for _, q := range []string{
				`UPDATE versions_checks SET last_check_at = 1796115600000, last_outcome = 'waiting', last_reason = 'conversion', last_found = '1.1.0', in_use = '1.0.0'`,
				`INSERT INTO versions_items (kind, name, version, state, asked) VALUES ('nestbox', 'nestbox', '1.0.0', 'in_use', '` + c.before + `')`,
				`UPDATE versions_items SET state = 'available', asked = '` + c.asked + `' WHERE version = '1.1.0'`,
			} {
				if _, err := tx.Exec(q); err != nil {
					return err
				}
			}
			return nil
		})
		e.Settle()
		if err != nil || e.waits() != "1.1.0" {
			t.Fatalf("%s: %v, waits %q", c.name, err, e.waits())
		}
		e.Restart()
		if e.waits() != "" {
			t.Errorf("%s: the notice stays open for %s", c.name, e.waits())
		}
		if got := e.switchText(); got != "up to date" {
			t.Errorf("%s: shown as %q", c.name, got)
		}
		if err := e.m.load(); err != nil {
			t.Fatal(err)
		}
		if s := e.m.st; s.Waiting != "" || s.Forced != c.forced || s.AtOnce != c.atOnce || s.Outcome != api.OutcomeUpToDate {
			t.Errorf("%s: the state is %+v", c.name, s)
		}
		if was, now := e.m.vers["1.0.0"], e.m.vers["1.1.0"]; was.State != items.Verified || now.State != items.InUse {
			t.Errorf("%s: 1.0.0 is %s, 1.1.0 is %s", c.name, was.State, now.State)
		}
	}
}

// Who asked, and for what, is there for the next warden.
func TestWhatWasAskedForIsReadAsItWasKept(t *testing.T) {
	t.Parallel()
	session := switchlog.Asker{Type: switchlog.AskedBySession, Folder: "a", Session: "s1", Address: "box/a/1"}
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	for name, ask := range map[string]func(){
		"nothing":                func() {},
		"a version":              func() { e.m.askAtOnce("1.1.0", &session) },
		"a version, not by whom": func() { e.m.askAtOnce("1.1.0", nil) },
	} {
		e.m.st = state{WardenVersion: "1.0.0"}
		e.m.saveState()
		ask()
		e.m.saveState()
		want := e.m.st
		if err := e.m.load(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(e.m.st, want) {
			t.Errorf("%s: read as %+v, was %+v", name, e.m.st, want)
		}
		for v, it := range e.m.vers {
			if it.State == items.Available && it.Asked == nil {
				t.Errorf("%s: a row of %s is left", name, v)
			}
		}
	}
}

// The first who asked for a version stays, and a complete update leaves nothing.
func TestWhoAskedFirstStaysAndEndsWithItsUpdate(t *testing.T) {
	t.Parallel()
	terminal, program := switchlog.Asker{Type: switchlog.AskedByTerminal}, switchlog.Asker{Type: switchlog.AskedByProgram}
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	e.m.askAtOnce("1.0.0", &terminal)
	e.m.askAtOnce("1.0.0", &program)
	if s := e.m.st; s.Forced != "1.0.0" || !s.AtOnce || s.By == nil || s.By.Type != switchlog.AskedByTerminal {
		t.Errorf("kept: %+v, by %+v", s, s.By)
	}
	e.m.endOpts()
	for v, it := range e.m.vers {
		if it.Asked != nil {
			t.Errorf("%s is still asked for: %+v", v, it.Asked)
		}
	}
}

// Who had asked for one version is not who asks for the next one.
func TestTheNextRequestNamesWhoAskedForIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.m.askAtOnce("1.0.0", &switchlog.Asker{Type: switchlog.AskedByTerminal})
	e.m.askAtOnce("1.1.0", &switchlog.Asker{Type: switchlog.AskedByProgram})
	if s := e.m.st; s.By == nil || s.By.Type != switchlog.AskedByProgram || s.Forced != "1.1.0" || !s.AtOnce {
		t.Errorf("%+v, by %+v", s, s.By)
	}
}
