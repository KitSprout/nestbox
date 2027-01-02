package extensions_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// runsBeside is an extension with a background service; on is the field of that name, "" where its
// manifest does not have it.
func runsBeside(on string) string {
	return `, "commands": [` + goes + `], "service": {"run": ["sh", "-c", "sleep 1000"], "without": "messages from the server do not arrive"` + on + `}`
}

const (
	offAtFirst = `, "on": false`
	onAtFirst  = `, "on": true`
)

// serves checks whether the service of notes is on, and runs so.
func (w *world) serves(when string, on bool) {
	w.t.Helper()
	w.Settle()
	state, pid := w.listOfHeld("notes"), w.Keeper.PIDOf(ipc.Extension("notes"))
	if want := map[bool]string{true: ipc.StateRunning, false: ipc.HoldOff}[on]; state != want || (pid != 0) != on {
		w.t.Errorf("%s: its service is %s, as the process %d", when, state, pid)
	}
	// What an uninstall says that it stops.
	if err := w.c.Tx(func(tx *store.Tx) error {
		n, err := tables.ServicesOn(tx)
		if (n == 1) != on || n > 1 {
			w.t.Errorf("%s: %d services are counted", when, n)
		}
		return err
	}); err != nil {
		w.t.Error(err)
	}
}

// turn has the service of notes on or off, as its commands do.
func (w *world) turn(on bool) {
	w.t.Helper()
	p, e := w.atTerminal(extform.KindSet, extform.SetContent{Extension: "notes", From: w.row("notes").Revision, ServiceAlone: true, Choices: extform.Wanted{Service: &extform.ServiceChoice{On: on}}})
	if e != nil {
		w.t.Fatal(e)
	}
	w.yes(p.ID)
}

// Added, the service of one whose manifest says so is off: the statement and the result say
// it, and nothing of it runs until the user turns it on; then it stays on.
func TestAServiceThatIsOffAtFirstRunsOnceTheUserTurnsItOn(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.tag("1.0.0", runsBeside(offAtFirst))
	w, _ := newVersions(t, 1<<30, nil)
	p, e := w.propose(extform.KindAdd, `{"source":"`+r.address()+`"}`)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(p.Statement, "Add notes 1.0.0 from "+r.address()+", whose programs run as your user.\n") ||
		!strings.HasSuffix(p.Statement, `
Permission: A background service runs all the time and starts with nestbox.
Its background service: off at first
Runs its background service: no
Applies once it is prepared.`) {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	w.Confirm("e", p.ID)
	if s := w.state(p.ID); s.State != "applied" || s.Outcome != "notes was added; run 'nestbox help notes' to see its commands. Its background service is off: messages from the server do not arrive; run 'nestbox extensions start notes' to turn it on." {
		t.Errorf("%+v", s)
	}
	w.serves("added", false)
	w.RestartKeeper()
	w.Restart()
	w.serves("after a restart of the host", false)
	w.turn(true)
	w.serves("turned on", true)
	if s := w.state(p.ID); s.Outcome != "notes was added; run 'nestbox help notes' to see its commands." {
		t.Errorf("turned on, its add says %q", s.Outcome)
	}
	r.tag("1.1.0", runsBeside(offAtFirst))
	p, e = w.propose(extform.KindUpdate, `{"extension":"notes"}`)
	if e != nil || strings.Contains(p.Statement, "ackground service: ") || strings.Contains(p.Statement, "Permission") {
		t.Fatalf("%+v\n%s", e, p.Statement)
	}
	w.Confirm("e", p.ID)
	if w.row("notes").Version != "1.1.0" {
		t.Errorf("%+v", w.state(p.ID))
	}
	w.serves("updated", true)
}

// A proposal can go the other way than the manifest, and its statement says which it is.
func TestAProposalSaysWhetherTheServiceIsOnAtFirst(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		on, more string // of its manifest, and of the proposal
		runs     bool
	}{
		{offAtFirst, `,"choices":{"service":{"on":true}}`, true},
		{offAtFirst, `,"choices":{}`, false},
		{onAtFirst, `,"choices":{"service":{"on":false}}`, false},
		{onAtFirst, ``, true},
		{``, ``, true},
	} {
		r := newRepo(t)
		r.tag("1.0.0", runsBeside(c.on))
		w, _ := newVersions(t, 1<<30, nil)
		p, e := w.propose(extform.KindAdd, `{"source":"`+r.address()+`"`+c.more+`}`)
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(p.Statement, "\nIts background service: off at first\n") == c.runs || strings.Contains(p.Statement, "; its background service runs all the time.\n") != c.runs ||
			!strings.Contains(p.Statement, "\nRuns its background service: "+map[bool]string{true: "yes", false: "no"}[c.runs]+"\n") ||
			!strings.Contains(p.Statement, "\nPermission: A background service runs all the time and starts with nestbox.\n") {
			t.Errorf("%s with %s:\n%s", c.on, c.more, p.Statement)
		}
		w.Confirm("e", p.ID)
		if s := w.state(p.ID); s.State != "applied" || strings.Contains(s.Outcome, "is off") == c.runs {
			t.Errorf("%s with %s: %+v", c.on, c.more, s)
		}
		w.serves(c.on+c.more, c.runs)
	}
}

// What the user has counts from then on: neither a later version, nor the way back, nor an
// edit in place asks the manifest again.
func TestALaterManifestLeavesTheServiceAsTheUserHasIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		was, is string
		runs    bool
	}{
		"on, and off at first later":  {"", offAtFirst, true},
		"off, and on at first later":  {"", onAtFirst, false},
		"off at first, and on later":  {offAtFirst, onAtFirst, false},
		"off at first, and no longer": {offAtFirst, "", false},
	} {
		r := newRepo(t)
		r.tag("1.0.0", runsBeside(c.was))
		dir := ""
		w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
			dir = filepath.Join(lay.Home, "place")
			r.write("1.0.0", dir)
		})
		w.must(extform.KindAdd, `{"source":"`+r.address()+`"}`)
		if c.was == "" && !c.runs {
			w.turn(false)
		}
		w.serves(name, c.runs)
		r.tag("1.1.0", runsBeside(c.is))
		p, e := w.propose(extform.KindUpdate, `{"extension":"notes"}`)
		if e != nil || strings.Contains(p.Statement, "ackground service: ") || strings.Contains(p.Statement, "Permission") {
			t.Fatalf("%s: it is asked about: %+v\n%s", name, e, p.Statement)
		}
		w.Confirm("e", p.ID)
		if s := w.state(p.ID); s.Outcome != "notes was updated from version 1.0.0 to 1.1.0; 'nestbox extensions update notes --back' goes back." {
			t.Errorf("%s: %+v", name, s)
		}
		w.serves(name+", updated", c.runs)
		w.must(extform.KindUpdate, `{"extension":"notes","back":true}`)
		w.serves(name+", taken back", c.runs)

		w.must(extform.KindRemove, `{"extension":"notes"}`)
		w.must(extform.KindAdd, `{"source":"`+dir+`"}`)
		if c.was == "" && !c.runs {
			w.turn(false)
		}
		if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(r.versions["1.1.0"][manifest.File]), 0o600); err != nil {
			t.Fatal(err)
		}
		w.serves(name+", edited in place", c.runs)
		w.must(extform.KindUpdate, `{"extension":"notes"}`)
		w.serves(name+", taken up", c.runs)
	}
}

// An update that brings such a service has it off where nobody chooses, and on where that is
// chosen; the same for one that the folder of an extension in place gains.
func TestAnUpdateThatBringsAServiceOffAtFirstLeavesItOff(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		more, outcome string
		runs          bool
	}{
		"left as it is": {"", "notes is updated to 1.1.0; its service is off: messages from the server do not arrive; run 'nestbox extensions start notes' to turn it on.", false},
		"chosen":        {`,"choices":{"service":{"on":true}}`, "notes was updated from version 1.0.0 to 1.1.0; 'nestbox extensions update notes --back' goes back.", true},
	} {
		r := newRepo(t)
		r.tag("1.0.0", `, "commands": [`+goes+`]`)
		w, _ := newVersions(t, 1<<30, nil)
		w.must(extform.KindAdd, `{"source":"`+r.address()+`"}`)
		r.tag("1.1.0", runsBeside(offAtFirst))
		p, e := w.propose(extform.KindUpdate, `{"extension":"notes"`+c.more+`}`)
		if e != nil {
			t.Fatal(e)
		}
		row := map[bool]string{true: "yes", false: "no"}[c.runs]
		if !strings.Contains(p.Statement, "\nRuns its background service: "+row+"\nPermission: A background service runs all the time and starts with nestbox.\n") ||
			strings.Contains(p.Statement, "; its background service runs.\n") != c.runs || strings.Contains(p.Statement, "Without its background service") != c.runs {
			t.Errorf("%s: the statement:\n%s", name, p.Statement)
		}
		w.Confirm("e", p.ID)
		if s := w.state(p.ID); s.State != "applied" || s.Outcome != c.outcome {
			t.Errorf("%s: %+v", name, s)
		}
		w.serves(name, c.runs)
	}
	r := newRepo(t)
	r.tag("1.0.0", `, "commands": [`+goes+`]`)
	r.tag("1.1.0", runsBeside(offAtFirst))
	dir := ""
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		dir = filepath.Join(lay.Home, "place")
		r.write("1.0.0", dir)
	})
	w.must(extform.KindAdd, `{"source":"`+dir+`"}`)
	r.write("1.1.0", dir)
	if got := w.listOfHeld("notes"); got != ipc.StateHeld {
		t.Errorf("gained in place and not asked about, it is %s", got)
	}
	w.must(extform.KindUpdate, `{"extension":"notes"}`)
	w.serves("asked about in place", false)
}
