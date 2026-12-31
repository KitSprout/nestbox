package waiting

import (
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

type holder struct{ c core.Core }

func (*holder) Name() string              { return "versions" }
func (*holder) Declare(d *decl.Decl)      { d.Code(Code) }
func (h *holder) Start(c core.Core) error { h.c = c; return nil }

// What each release that waits says, in its event and where the versions are shown.
func TestTheNoticeOfEachReasonAndHowItStands(t *testing.T) {
	t.Parallel()
	rests := func(taken bool, names ...string) items.Waiting {
		var out []placing.Resting
		for _, n := range names {
			out = append(out, placing.Resting{Extension: switchlog.Extension{Name: n, Version: "1.4.0"}, Taken: taken})
		}
		return ByExtensions("0.6.0", out)
	}
	conversion := func(change func(*Of)) Of {
		w := Of{Waiting: items.Waiting{Version: "0.6.0", Minimum: "0.6.0", Reason: api.ReasonConversion}, Page: func(v string) string { return "https://example.com/" + v }}
		if change != nil {
			change(&w)
		}
		return w
	}
	claude := items.Waiting{Version: "0.6.0", Minimum: "2.1.400", Reason: api.ReasonClaudeMinimum}
	const stops = "nestbox 0.6.0 is available and needs all services to stop briefly: "
	for name, c := range map[string]struct {
		w                  Of
		text, brief, shown string
	}{
		"a conversion": {conversion(nil), stops + "run 'nestbox update' to update.", "0.6.0 needs 'nestbox update'", "0.6.0 needs 'nestbox update'"},
		"with an extension": {conversion(func(w *Of) { w.Extensions = true }), stops + "run 'nestbox update' to update. Extensions that do not run on it stay stopped until they are updated; the command lists them.",
			"0.6.0 needs 'nestbox update'", "0.6.0 needs 'nestbox update'"},
		"for some folders alone": {conversion(func(w *Of) { w.Of = []string{"docs", "web"} }),
			stops + "run 'nestbox update' to update, or restart the services of docs, web, which still run an older nestbox; the update then needs no stop.",
			"0.6.0 needs 'nestbox update'", "0.6.0 needs 'nestbox update'"},
		"another version first": {conversion(func(w *Of) { w.First = "0.5.9" }),
			"nestbox 0.6.0 is available, needs all services to stop briefly and does not convert this host's data: download nestbox 0.5.9 from https://example.com/0.5.9 and run its 'install' first.",
			"0.6.0 needs nestbox 0.5.9 first", "0.6.0 needs nestbox 0.5.9 first"},
		"another version first, with its code": {conversion(func(w *Of) { w.First, w.Code, w.Extensions = "0.5.9", choice.DataTooOld, true }),
			"nestbox 0.6.0 is available, needs all services to stop briefly and does not convert this host's data: download nestbox 0.5.9 from https://example.com/0.5.9 and run its 'install' first. Extensions that do not run on it stay stopped until they are updated; install names them.",
			"0.6.0 needs nestbox 0.5.9 first", "0.6.0 needs nestbox 0.5.9 first"},
		"a refused release on the way": {conversion(func(w *Of) { w.First, w.Code = "0.5.9", releases.RefusedHashMismatch }),
			"nestbox 0.6.0 is available and needs all services to stop briefly, and the way to it goes by a release that was refused (hash mismatch): download nestbox 0.5.9 from https://example.com/0.5.9 and run its 'install' first.",
			"0.6.0 needs nestbox 0.5.9 first", "0.6.0 needs nestbox 0.5.9 first"},
		"a refused release on the way, with an extension": {conversion(func(w *Of) { w.First, w.Code, w.Extensions = "0.5.9", releases.RefusedHashMismatch, true }),
			"nestbox 0.6.0 is available and needs all services to stop briefly, and the way to it goes by a release that was refused (hash mismatch): download nestbox 0.5.9 from https://example.com/0.5.9 and run its 'install' first. Extensions that do not run on it stay stopped until they are updated; install names them.",
			"0.6.0 needs nestbox 0.5.9 first", "0.6.0 needs nestbox 0.5.9 first"},
		"an extension": {Of{Waiting: rests(false, "feeds")}, "nestbox 0.6.0 is available; feeds 1.4.0 does not run on it: run 'nestbox update' to update anyway. nestbox then updates it, if a version that fits is out; else it cannot run until it is changed, and the command says how.",
			"0.6.0 waits for feeds 1.4.0", "0.6.0 waits: feeds 1.4.0 does not run on it"},
		"two extensions": {Of{Waiting: rests(false, "feeds", "notes")}, "nestbox 0.6.0 is available; feeds 1.4.0, notes 1.4.0 do not run on it: run 'nestbox update' to update anyway. nestbox then updates each for which a version that fits is out; the others cannot run until they are changed, and the command says how.",
			"0.6.0 waits for feeds 1.4.0, notes 1.4.0", "0.6.0 waits: feeds 1.4.0, notes 1.4.0 do not run on it"},
		"a name": {Of{Waiting: rests(true, "notes")}, "nestbox 0.6.0 is available, but it has commands with the same name as these extensions (notes): for each, run 'nestbox extensions remove <name>', then add it again with --as <another name>.",
			"0.6.0 waits for notes", "0.6.0 waits: notes has the name of one of its commands"},
		"a Claude Code, with its updates off": {Of{Waiting: claude}, "nestbox 0.6.0 is available and needs Claude Code 2.1.400 or newer, and update.claude is off: run 'nestbox update' to update both.",
			"0.6.0 needs Claude Code 2.1.400", "0.6.0 needs Claude Code 2.1.400 or newer"},
		"a Claude Code that is not there": {Of{Waiting: claude, Why: "the newest on the channel stable is 2.1.350"},
			"nestbox 0.6.0 is available and needs Claude Code 2.1.400 or newer, and none comes along (the newest on the channel stable is 2.1.350): it is taken once there is one; 'nestbox update' tries at once.",
			"0.6.0 needs Claude Code 2.1.400", "0.6.0 needs Claude Code 2.1.400 or newer"},
	} {
		x := &holder{}
		h := coretest.New(t, coretest.Options{}, x)
		former := Of{Waiting: items.Waiting{Version: "0.5.9", Reason: api.ReasonConversion}}
		Open(x.c, former)
		Open(x.c, c.w)
		CloseOthers(x.c, &c.w.Waiting)
		h.Settle()
		open := h.Events(false)
		if len(open) != 1 || open[0].State != events.Open {
			t.Fatalf("%s: %+v", name, open)
		}
		if open[0].Text() != c.text || open[0].Brief != c.brief {
			t.Errorf("%s:\n%s\n%s", name, open[0].Text(), open[0].Brief)
		}
		if got := Standing(&c.w.Waiting).Text(); got != c.shown {
			t.Errorf("%s: shown as %q", name, got)
		}
		Close(x.c, &c.w.Waiting)
		if h.Settle(); len(h.Events(false)) != 0 {
			t.Errorf("%s: it stays open", name)
		}
	}
}
