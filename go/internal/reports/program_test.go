package reports_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/reports"
)

// parts gives every part with each thing in it that can be there or not.
type parts struct{ c core.Core }

func (*parts) Name() string       { return "parts" }
func (*parts) Declare(*decl.Decl) {}

func (p *parts) Start(c core.Core) error {
	p.c = c
	text := func(s string) *string { return &s }
	number := func(v float64) *float64 { return &v }
	c.Publish(facts.SetClaudeVersion(ipc.Folder(core.EntryFolder), "2.1.352"))
	c.Publish(facts.SetEnviron([]string{"PATH=" + os.Getenv("PATH")}))
	c.Contribute(core.ReportAccounts(func() reportdoc.Accounts {
		return reportdoc.Accounts{InUse: &reportdoc.HostLogin{ID: text("1f2e3d4c"), State: "valid", Expires: reportdoc.Window{Earlier: "2026-12-31T12:00:00Z", Later: "unknown"}},
			Rows: []reportdoc.Login{{Login: "1f2e3d4c", Email: text("you@example.com"), Organization: text("Acme & <Sons>")}, {Login: "aa11bb22"}, {Login: "elsewhere"}},
			LoginOf: func(org string, _ time.Time) string {
				return map[string]string{"org-a": "1f2e3d4c", "org-b": "aa11bb22"}[org]
			}}
	}))
	c.Contribute(core.ReportPart(func(period reportdoc.Period, out *reportdoc.Parts) {
		read := func(d time.Duration) string { return at(period.Until.Add(-d)) }
		out.Usage = reportdoc.Given([]reportdoc.Usage{
			{Login: text("1f2e3d4c"), Plan: text("max_5x"), ReadAt: read(3 * time.Hour), State: "ok", Quotas: []reportdoc.Quota{
				{Kind: "session", Percent: number(0.25), ResetsAt: text(at(period.Until.Add(time.Hour))), Severity: text("normal")},
				{Kind: "weekly", Scope: text("model-a")}}},
			{Login: text("1f2e3d4c"), ReadAt: read(2 * time.Hour), State: "unavailable", Reason: text("timeout"), Quotas: []reportdoc.Quota{}},
			{ReadAt: read(time.Hour), State: "unavailable", Reason: text("login_invalid"), Quotas: []reportdoc.Quota{}}})
		out.Plans = map[string]string{"1f2e3d4c": "max_5x"}
		out.FolderDays = reportdoc.Given([]reportdoc.FolderDay{{Folder: "docs", Day: "2026-12-31", Restarts: 2, UnplannedRestarts: 1, OfflineSeconds: 34, Versions: []string{"2.1.352"}},
			{Folder: "web", Day: "2026-12-31", UnobservedSeconds: 86400, Versions: []string{}}})
	}))
	c.Contribute(core.TokenCounter(func(from, to time.Time) reportdoc.Count {
		return func(context.Context) ([]reportdoc.Counted, error) {
			row := func(org, model string, usd *float64) reportdoc.Counted {
				return reportdoc.Counted{Organization: org, Tokens: reportdoc.Tokens{Hour: at(to.Add(-time.Hour)), Model: model, Calls: 14, Input: 5120, Output: 9310,
					CacheWrite5m: 41000, CacheWrite1h: 7, CacheRead: 812000, CostUSD: usd}}
			}
			return []reportdoc.Counted{row("org-a", "model-a", number(0.482113)), row("org-b", "model-b", nil), row("org-x", "model-a", number(1e-6))}, nil
		}
	}))
	c.On(core.OnNotify(core.NotifyLoginCheck, core.Observe, func(any) { c.Notify(core.NotifyLoginRead, nil) }))
	_, _ = c.SettingsFiles().Reload()
	return nil
}

// The program is given the envelope on a line, with nestbox's own program first in PATH, so
// that it can answer by it.
func TestTheProgramOfAReportIsGivenTheEnvelopeAndNestboxItself(t *testing.T) {
	t.Parallel()
	w := &world{t: t}
	w.Harness = coretest.New(t, coretest.Options{Folders: []string{"web"}, HostClock: true}, &keeps{w}, &parts{}, reports.New())
	w.Settle()
	w.program("ship", extdir.Interface)
	if e, refused := envelope.Decode([]byte(w.kept("ship", "got"))); refused != nil || e.Type != "report" || len(e.Body.(*envelope.Report).Usage.Rows) != 2 {
		t.Errorf("%+v, %v", e, refused)
	}
	if got := w.kept("ship", "path"); got != filepath.Dir(w.Layout.Bin())+":"+os.Getenv("PATH") {
		t.Errorf("its PATH: %s", got)
	}
}

// One that is written for an interface which is served no more is given none, and what was
// chosen stays; once it is another the report comes at once, and covers all since the last.
func TestTheReportOfAnExtensionOnAnInterfaceOfBeforeWaitsForItsUpdate(t *testing.T) {
	t.Parallel()
	w := &world{t: t}
	w.Harness = coretest.New(t, coretest.Options{Folders: []string{"web"}, HostClock: true}, &keeps{w}, &parts{}, reports.New())
	w.Settle()
	begin := w.Clock.Now()
	w.program("ship", extdir.Interface)
	w.program("ship", extdir.Former)
	first := w.kept("ship", "got")
	w.Advance(5 * time.Hour)
	if w.kept("ship", "got") != first {
		t.Fatal("it was given one")
	}
	if got := w.state("ship"); got != "problem interface 1 is not served by this version; once it is written for interface 2, run 'nestbox extensions update ship'" {
		t.Errorf("it stands as %q", got)
	}
	w.program("ship", extdir.Interface)
	e, _ := envelope.Decode([]byte(w.kept("ship", "got")))
	if r, ok := e.Body.(*envelope.Report); !ok || !r.Since.Equal(begin) || !r.Until.Equal(w.Clock.Now()) || w.state("ship") != "ok " {
		t.Errorf("then %+v, %s", e.Body, w.state("ship"))
	}
}

// kept is a file that the program of the extension wrote.
func (w *world) kept(name, file string) string {
	w.t.Helper()
	b, err := os.ReadFile(filepath.Join(w.Layout.ExtensionData(name), file))
	if err != nil {
		w.t.Fatal(err, w.state(name))
	}
	return string(b)
}

// keeps is the world without its parts: it only keeps the core.
type keeps struct{ w *world }

func (*keeps) Name() string              { return "keeps" }
func (*keeps) Declare(*decl.Decl)        {}
func (k *keeps) Start(c core.Core) error { k.w.c = c; return nil }

// program installs an extension whose report runs a script that keeps what it is given, with
// the report on, or changes it to a manifest of the interface.
func (w *world) program(name, number string) {
	w.t.Helper()
	dir := filepath.Join(w.Layout.Home, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	for file, text := range map[string]string{manifest.File: strings.Replace(extdir.Head(name, "1.0.0", "b"), extdir.Interface, number, 1) +
		`, "report": {"every": "1h", "run": ["sh", "./take.sh"]}}`, "take.sh": `cat > "$NESTBOX_EXT_DATA/got"; printf %s "$PATH" > "$NESTBOX_EXT_DATA/path"` + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
	c := manifest.ReportChoice{On: true, Every: time.Hour}
	if err := coretest.SaveExtension(w.Layout, name, extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}, Report: &c}); err != nil {
		w.t.Fatal(err)
	}
	w.changed(name)
}
