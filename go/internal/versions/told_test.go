package versions

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/installed"
	"nestbox/internal/coretest"
	"nestbox/internal/download"
	"nestbox/internal/extform"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/nestbox"
)

// teller is a host whose sessions ask for their texts.
type teller struct {
	*coretest.Harness
	x *idle
}

func newTeller(t *testing.T) *teller {
	noDist := claude.WithDist(func(core.Core) (download.Dist, error) { return nil, os.ErrNotExist })
	x := &idle{}
	h := coretest.New(t, coretest.Options{Version: "0.5.1", Folders: []string{"docs", "web"}}, x,
		New(Options{Claude: []claude.Option{noDist}, Nestbox: []nestbox.Option{nestbox.WithoutKeys()}}))
	h.Settle()
	return &teller{h, x}
}

func (h *teller) text(event, folder, session, local string) string {
	h.T.Helper()
	text := h.lost(event, folder, session, local)
	h.x.c.Notify(core.NotifyTextArrived, "t-1")
	h.Settle()
	return text
}

// lost is what the user is shown in a turn of theirs, whose text does not arrive.
func (h *teller) lost(event, folder, session, local string) string {
	p := h.x.c.Text(hooktext.Request{Event: event, Folder: folder, Session: session, LocalSession: local, ID: "t-1", User: true})
	line, _, _ := strings.Cut(p.Shown, "\n")
	if want := "nestbox has shown the user this: " + line; p.Shown == "" && p.Context != "" || p.Shown != "" && !strings.HasPrefix(p.Context, want) {
		h.T.Errorf("the user is shown %q, and Claude is told %q", p.Shown, p.Context)
	}
	return p.Shown
}

func (h *teller) ended(id, outcome, stage, code, detail string, change func(*switchlog.Journal)) {
	j := &switchlog.Journal{ID: id, Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.5.0", To: "0.5.1",
		AskedBy: &switchlog.Asker{Type: switchlog.AskedBySession, Folder: "web", Session: "local-1"}}
	if change != nil {
		change(j)
	}
	j.Begin(stage, h.Clock.Now())
	j.End(outcome, code, detail, h.Clock.Now())
	h.SwitchGoesTo(j)
	h.Settle()
}

// plant writes the row of Claude Code's switches, and has nestbox start on it.
func (h *teller) plant(c items.Checks) {
	h.T.Helper()
	if err := h.x.c.Tx(func(tx *store.Tx) error { return items.Of(items.Claude, h.x.c.Log()).PutChecks(tx, c) }); err != nil {
		h.T.Fatal(err)
	}
	h.Restart()
}

func TestTheSessionThatAskedIsToldHowTheSwitchEnded(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		outcome, stage, code, detail string
		change                       func(*switchlog.Journal)
		want                         string
	}{
		"done": {switchlog.OutcomeDone, switchlog.StageDone, "", "", nil, "nestbox was updated from 0.5.0 to 0.5.1."},
		"by an install": {switchlog.OutcomeDone, switchlog.StageDone, "", "", func(j *switchlog.Journal) { j.Caller = switchlog.CallerInstall },
			"nestbox was updated from 0.5.0 to 0.5.1."},
		"to an earlier one": {switchlog.OutcomeDone, switchlog.StageDone, "", "", func(j *switchlog.Journal) { j.From, j.Kind = "0.6.0", switchlog.KindRestore },
			"nestbox went back from 0.6.0 to 0.5.1."},
		"it went back": {switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeConvertFailed, "a table\nis damaged.", func(j *switchlog.Journal) { j.From, j.To = "0.5.1", "0.5.2" },
			"The update to 0.5.2 failed while converting the stored data: a table is damaged. nestbox 0.5.1 runs again."},
		"it was cut off": {switchlog.OutcomeReturned, switchlog.StageWarden, switchlog.CodeCutOff, "x", func(j *switchlog.Journal) { j.From, j.To = "0.5.1", "0.5.2" },
			"The update to 0.5.2 failed while starting its background process: the switch was cut off. nestbox 0.5.1 runs again."},
		"it was refused": {switchlog.OutcomeFailed, switchlog.StageBackup, switchlog.CodeNoSpace, "", func(j *switchlog.Journal) { j.From, j.To = "0.5.1", "0.5.2" },
			"The update to 0.5.2 failed while copying the stored data: too little free disk. nestbox 0.5.1 runs on."},
		"an install failed and stays": {switchlog.OutcomeFailed, switchlog.StageStart, switchlog.CodeStartFailed, "", func(j *switchlog.Journal) { j.Caller = switchlog.CallerInstall },
			"The update to 0.5.1 failed while starting it: it did not start. nestbox 0.5.1 stays in place."},
		"the user ended it": {switchlog.OutcomeFailed, switchlog.StageCheck, switchlog.CodeCancelled, "", nil, ""},
		"at a terminal":     {switchlog.OutcomeDone, switchlog.StageDone, "", "", func(j *switchlog.Journal) { j.AskedBy.Type = switchlog.AskedByTerminal }, ""},
		"by itself":         {switchlog.OutcomeDone, switchlog.StageDone, "", "", func(j *switchlog.Journal) { j.AskedBy = nil }, ""},
	} {
		h := newTeller(t)
		h.ended("sw-1", c.outcome, c.stage, c.code, c.detail, c.change)
		want := c.want
		if got := h.text("UserPromptSubmit", "web", "cse_9", "local-1"); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// It comes once, in the text of a start or a turn, whichever is first, to that session alone,
// also where nestbox restarted before and after.
func TestTheResultIsToldOnceAndToThatSessionAlone(t *testing.T) {
	t.Parallel()
	const done = "nestbox was updated from 0.5.0 to 0.5.1."
	h := newTeller(t)
	h.ended("sw-1", switchlog.OutcomeDone, switchlog.StageDone, "", "", nil)
	for _, r := range [][4]string{{"SessionStart", "web", "cse_1", "local-1"}, {"UserPromptSubmit", "web", "cse_1", "local-2"}, {"UserPromptSubmit", "docs", "cse_1", "local-1"},
		{"PostToolUse", "web", "cse_1", "local-1"}, {"UserPromptSubmit", "web", "cse_1", ""}} {
		if got := h.text(r[0], r[1], r[2], r[3]); got != "" {
			t.Errorf("%v: %q", r, got)
		}
	}
	if p := h.x.c.Text(hooktext.Request{Event: "UserPromptSubmit", Folder: "web", Session: "cse_1", LocalSession: "local-1", ID: "t-0"}); p.Context != "" || p.Shown != "" {
		t.Errorf("a turn that the user did not begin: %+v", p)
	}
	h.Restart()
	if got := h.lost("UserPromptSubmit", "web", "cse_1", "local-1"); got != done {
		t.Errorf("a text that is lost: %q", got)
	}
	h.x.c.Notify(core.NotifyTextArrived, "t-2") // of another request
	h.Settle()
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != done {
		t.Errorf("the next turn after a restart: %q", got)
	}
	for range 2 {
		if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != "" {
			t.Errorf("once more: %q", got)
		}
		h.Restart()
	}
	h.ended("sw-2", switchlog.OutcomeDone, switchlog.StageDone, "", "", func(j *switchlog.Journal) { j.AskedBy.Session = "cse_1" })
	if got := h.text("UserPromptSubmit", "web", "cse_1", ""); got != done {
		t.Errorf("the next switch, asked for by the id of the service: %q", got)
	}
}

// What a conversion could not keep comes with the result, a few of many, and not where the
// data went back.
func TestTheNotesOfAConversionComeWithTheResult(t *testing.T) {
	t.Parallel()
	h := newTeller(t)
	note := func(id string, n int) {
		var lines []switchlog.Line
		for i := range n {
			lines = append(lines, switchlog.Line{What: "x", Entry: fmt.Sprint(i), Text: fmt.Sprintf("Note %d.", i+1), Tell: true})
		}
		lines = append(lines, switchlog.Line{What: "x", Entry: "y", Text: "Not for the user."})
		if err := switchlog.WriteRecord(h.Layout, h.Clock, id, "0.5.1", lines); err != nil {
			t.Fatal(err)
		}
	}
	const head = "nestbox was updated from 0.5.0 to 0.5.1." + "\nThe update could not keep this as it was:\n- Note 1."
	note("sw-1", 1)
	h.ended("sw-1", switchlog.OutcomeDone, switchlog.StageDone, "", "", nil)
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != head {
		t.Errorf("%q", got)
	}
	note("sw-2", 7)
	h.ended("sw-2", switchlog.OutcomeDone, switchlog.StageDone, "", "", nil)
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != head+"\n- Note 2.\n- Note 3.\n- Note 4.\n- Note 5.\n- and 2 more, which 'nestbox version' shows" {
		t.Errorf("%q", got)
	}
	note("sw-3", 1)
	h.ended("sw-3", switchlog.OutcomeFailed, switchlog.StageStart, switchlog.CodeStartFailed, "", nil)
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); !strings.HasSuffix(got, "- Note 1.") {
		t.Errorf("it failed and stays: %q", got)
	}
	note("sw-4", 1)
	h.ended("sw-4", switchlog.OutcomeReturned, switchlog.StageStart, switchlog.CodeStartFailed, "", nil)
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got == "" || strings.Contains(got, "Note") {
		t.Errorf("it went back: %q", got)
	}
}

func TestTheLineOfASwitchOfClaudeCode(t *testing.T) {
	for want, s := range map[string]*items.Switch{
		"Claude Code was updated from 2.1.1 to 2.1.2.":                                      {From: "2.1.1", To: "2.1.2", Outcome: switchlog.OutcomeDone},
		"Claude Code 2.1.2 is in use.":                                                      {To: "2.1.2", Outcome: switchlog.OutcomeDone},
		"The update to Claude Code 2.1.2 failed: not online. Claude Code 2.1.1 runs again.": {From: "2.1.1", To: "2.1.2", Outcome: switchlog.OutcomeReturned},
	} {
		if got := resultLine(s, "Claude Code", "Claude Code ", "not online", "2.1.1"); got != want {
			t.Errorf("%q", got)
		}
	}
}

// A session is known by its address too, which it keeps where its ids change.
func TestTheSessionThatAskedIsKnownByItsAddress(t *testing.T) {
	t.Parallel()
	h := newTeller(t)
	h.x.c.Publish(facts.SetSession("cse_7", &facts.Session{ID: "cse_7", Folder: "web", Address: "studio/web/3"}))
	h.ended("sw-1", switchlog.OutcomeDone, switchlog.StageDone, "", "", func(j *switchlog.Journal) { j.AskedBy.Address = "studio/web/3" })
	if got := h.text("UserPromptSubmit", "web", "cse_7", "local-7"); !strings.HasPrefix(got, "nestbox was updated") {
		t.Errorf("%q", got)
	}
}

// The row of a switch of Claude Code that ended before is told like one of nestbox: to who
// asked alone, once, with the version that runs.
func TestTheEndOfAClaudeCodeSwitchIsToldToWhoAskedAlone(t *testing.T) {
	t.Parallel()
	h := newTeller(t)
	h.plant(items.Checks{InUse: "2.1.1", LastSwitch: &items.Switch{ID: "sw-c", From: "2.1.1", To: "2.1.2", Outcome: switchlog.OutcomeReturned, Code: "not_online",
		At: h.Clock.Now(), By: &switchlog.Asker{Type: switchlog.AskedBySession, Folder: "web", Session: "local-1"}}})
	if got := h.text("UserPromptSubmit", "web", "cse_2", "local-2"); got != "" {
		t.Errorf("another session: %q", got)
	}
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != "The update to Claude Code 2.1.2 failed: not online. Claude Code 2.1.1 runs again." {
		t.Errorf("%q", got)
	}
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != "" {
		t.Errorf("once more: %q", got)
	}
}

// What became of the extensions that rested comes once they were all gone through, to the
// session that asked, also where it was told of the switch before.
func TestTheSessionThatAskedIsToldOfTheExtensions(t *testing.T) {
	t.Parallel()
	h := newTeller(t)
	rested := &restingReader{}
	h.x.c.Contribute(core.ExtensionReader(rested))
	h.ended("sw-1", switchlog.OutcomeDone, switchlog.StageDone, "", "", nil)
	rested.after = extform.AfterSwitch{Switch: "sw-1", Rows: []extform.Brought{{Name: "feeds", Text: "feeds runs again."}}}
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != "nestbox was updated from 0.5.0 to 0.5.1." {
		t.Errorf("while they are gone through: %q", got)
	}
	rested.after.Over, rested.after.Rows = true, append(rested.after.Rows, extform.Brought{Name: "notes", Text: "notes stays."})
	if got := h.text("UserPromptSubmit", "web", "cse_2", "local-2"); got != "" {
		t.Errorf("another session: %q", got)
	}
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != "feeds runs again.\nnotes stays." {
		t.Errorf("then: %q", got)
	}
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != "" {
		t.Errorf("once more: %q", got)
	}
	h.Restart()
	h.x.c.Contribute(core.ExtensionReader(rested))
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != "" {
		t.Errorf("once more after a restart: %q", got)
	}
	h.ended("sw-2", switchlog.OutcomeDone, switchlog.StageDone, "", "", nil) // whose extensions are not known yet
	if got := h.text("UserPromptSubmit", "web", "cse_1", "local-1"); got != "nestbox was updated from 0.5.0 to 0.5.1." {
		t.Errorf("after the next switch: %q", got)
	}
}

type restingReader struct {
	installed.Extensions
	after extform.AfterSwitch
}

func (r *restingReader) AfterSwitch() extform.AfterSwitch { return r.after }
