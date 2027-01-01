package reports_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/reports"
)

// world stands in for the modules that keep the parts, and for the
// extensions' programs.
type world struct {
	*coretest.Harness
	t *testing.T
	c core.Core
	// ends is how the program takes a report; every report it was given is in
	// given, by the extension.
	ends  func(name string) extform.Outcome
	given map[string][]report
	// orgs maps an organisation to its login; calls are the hours counted.
	orgs     map[string]string
	countErr error
	rows     []reportdoc.Counted // counted instead of a call each hour
	counts   [][2]time.Time
	loginAsk int
	// reads, when set, gets the line that an extension is given, while its program runs.
	reads func(name string, line []byte)
	// accountsErr is why the accounts cannot be read.
	accountsErr string
	live        bool // what choose turns on comes with each reading
}

func (w *world) Name() string         { return "world" }
func (w *world) Declare(d *decl.Decl) {}
func (w *world) Start(c core.Core) error {
	w.c = c
	c.Publish(facts.SetClaudeVersion(ipc.Folder(core.EntryFolder), "2.1.352"))
	c.Publish(facts.SetEnviron([]string{"PATH=/bin"}))
	id := "home"
	c.Contribute(core.ReportAccounts(func() reportdoc.Accounts {
		return reportdoc.Accounts{InUse: &reportdoc.HostLogin{ID: &id, State: "valid"}, Reason: w.accountsErr,
			Rows:    []reportdoc.Login{{Login: "home"}, {Login: "work"}, {Login: "elsewhere"}},
			LoginOf: func(org string, _ time.Time) string { return w.orgs[org] }}
	}))
	c.Contribute(core.ReportPart(func(p reportdoc.Period, out *reportdoc.Parts) {
		out.Usage = reportdoc.Given([]reportdoc.Usage{{Login: &id, ReadAt: p.Until.UTC().Format(time.RFC3339), State: "ok"}})
		out.Plans = map[string]string{"home": "Claude Ultra", "elsewhere": "Claude Pro"}
		out.FolderDays = reportdoc.NotKept[reportdoc.FolderDay]()
	}))
	c.Contribute(core.TokenCounter(func(from, to time.Time) reportdoc.Count {
		w.counts = append(w.counts, [2]time.Time{from, to})
		return func(context.Context) ([]reportdoc.Counted, error) {
			if w.rows != nil {
				return slices.Clone(w.rows), w.countErr
			}
			var rows []reportdoc.Counted
			for h := from.Truncate(time.Hour); h.Before(to); h = h.Add(time.Hour) {
				rows = append(rows, reportdoc.Counted{Organization: "org-w", Tokens: reportdoc.Tokens{Hour: h.UTC().Format(time.RFC3339), Model: "large", Calls: 1}})
			}
			return rows, w.countErr
		}
	}))
	c.On(core.OnNotify(core.NotifyLoginCheck, core.Observe, func(any) {
		w.loginAsk++
		c.Notify(core.NotifyLoginRead, nil)
	}))
	_, _ = c.SettingsFiles().Reload()
	return nil
}

// report is what the tests look at of a report that was given: its times as texts.
type report struct {
	Since, Until string
	Every        *string
	Host         envelope.ReportHost
	Accounts     envelope.Accounts
	Tokens       struct {
		envelope.Part
		Rows []hour
	}
}

type hour struct {
	Hour    string
	Account *string
}

func reportOf(e *envelope.Report) report {
	out := report{Since: at(e.Since.Time), Until: at(e.Until.Time), Every: e.Every, Host: e.Host, Accounts: e.Accounts}
	out.Tokens.Part = e.Tokens.Part
	for _, t := range e.Tokens.Rows {
		out.Tokens.Rows = append(out.Tokens.Rows, hour{at(t.Hour.Time), t.Account})
	}
	return out
}

// fresh makes a new module at each start of the warden.
type fresh struct{ w *world }

func (f *fresh) mk() *reports.Module {
	return reports.New(reports.WithRunner(func(_ context.Context, name string, form func() ([]byte, error), environ []string) extform.Outcome {
		line, err := form()
		if err != nil {
			f.w.t.Error(err)
		}
		e, refused := envelope.Decode(line)
		if refused != nil || e.Type != envelope.TypeReport.Name || !strings.HasSuffix(string(line), "}\n") {
			f.w.t.Fatalf("no report on a line: %v\n%s", refused, line)
		}
		if f.w.reads != nil {
			f.w.reads(name, line)
		}
		if !slices.Contains(environ, "PATH=/bin") {
			f.w.t.Errorf("the environment is not a service's: %v", environ)
		}
		f.w.given[name] = append(f.w.given[name], reportOf(e.Body.(*envelope.Report)))
		return f.w.ends(name)
	}))
}
func (f *fresh) Name() string            { return reports.Name }
func (f *fresh) Declare(d *decl.Decl)    { f.mk().Declare(d) }
func (f *fresh) Start(c core.Core) error { return f.mk().Start(c) }

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, given: map[string][]report{}, orgs: map[string]string{"org-w": "work"},
		ends: func(string) extform.Outcome { return extform.Outcome{End: extform.Done} }}
	w.Harness = coretest.New(t, coretest.Options{Folders: []string{"web"}, HostClock: true}, w, &fresh{w})
	w.Settle()
	return w
}

// choose writes the extension's record with the choice, as the command line
// does, and tells the warden.
func (w *world) choose(name string, on bool, every time.Duration) {
	w.t.Helper()
	dir := filepath.Join(w.Layout.Home, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(extdir.Head(name, "1.0.0", "b")+`,
		"report": {"every": "1h", "run": ["sh"]}}`), 0o600); err != nil {
		w.t.Fatal(err)
	}
	c := manifest.ReportChoice{On: on, Live: w.live, Every: every}
	if err := coretest.SaveExtension(w.Layout, name, extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}, Report: &c}); err != nil {
		w.t.Fatal(err)
	}
	w.changed(name)
}

func (w *world) changed(name string) {
	core.Extensions(w.c).Changed(name)
	w.Settle()
}

// read is a reading of the usage kept.
func (w *world) read() {
	w.c.Notify(core.NotifyUsageKept, nil)
	w.Settle()
}

func (w *world) settings(text string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(w.Layout.HostSettings()), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.Layout.HostSettings(), []byte("schema = 2\n"+text), 0o600); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		w.t.Fatal(err)
	}
	w.c.Notify(core.NotifySettings, nil)
	w.Settle()
}

func (w *world) last(name string) report {
	w.t.Helper()
	g := w.given[name]
	if len(g) == 0 {
		w.t.Fatalf("%s was given no report", name)
	}
	return g[len(g)-1]
}

func (w *world) listed() []extform.Listed {
	w.t.Helper()
	var rows []extform.Listed
	core.Extensions(w.c).Listed("", func(l []extform.Listed, _ error) { rows = l })
	w.Settle()
	return rows
}

func (w *world) note(name string) extform.LastRun {
	w.t.Helper()
	for _, x := range w.listed() {
		if x.Name == name {
			return *x.Report
		}
	}
	w.t.Fatalf("%s is not listed", name)
	return extform.LastRun{}
}

func (w *world) state(name string) string {
	w.t.Helper()
	for _, x := range w.listed() {
		if x.Name == name {
			return x.State + " " + x.Reason
		}
	}
	return "not listed"
}

func (w *world) late() []string {
	v, _ := w.c.Status().Host["extensions.late_reports"].Value.([]string)
	return v
}

func away(string) extform.Outcome {
	return extform.Outcome{End: extform.Later, Reason: "no route"}
}

var errForm = logx.Code(errors.New("another form"), "form_unknown")

func at(t time.Time) string { return clock.Calendar(t).UTC().Format(time.RFC3339) }
