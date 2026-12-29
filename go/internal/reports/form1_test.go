package reports_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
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
				{Kind: "session", Percent: number(41.25), ResetsAt: text(at(period.Until.Add(time.Hour))), Severity: text("normal")},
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

// An extension of interface 1 is given on standard input, byte for byte, what version 0.4.1
// gave it: testdata has that, taken before there was another form.
func TestAnExtensionOfInterface1IsGivenTheReportByteForByteAsBefore(t *testing.T) {
	t.Parallel()
	w := &world{t: t}
	w.Harness = coretest.New(t, coretest.Options{Folders: []string{"web"}, HostClock: true}, &keeps{w}, &parts{}, reports.New())
	w.Settle()
	w.program("ship", interface1, "cat > \"$NESTBOX_EXT_DATA/got\"")
	got, err := os.ReadFile(filepath.Join(w.Layout.ExtensionData("ship"), "got"))
	if err != nil {
		t.Fatal(err)
	}
	host := func(b []byte) string { // this machine's own
		begin, end := bytes.Index(b, []byte(`"host":{`)), bytes.Index(b, []byte(`"nestbox":"`))
		if begin < 0 || end < begin {
			t.Fatalf("no host in %s", b)
		}
		return zone.ReplaceAllString(string(b[:begin])+`"host":{...,`+string(b[end:]), `"time_zone":"..."`)
	}
	file := filepath.Join("testdata", "report-interface-1.json")
	if os.Getenv("NESTBOX_WRITE_REPORT_1") != "" {
		if err := os.WriteFile(file, []byte(host(got)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if host(got) != string(want) {
		t.Errorf("given\n%s\nand before\n%s", host(got), want)
	}
	if strings.HasSuffix(string(got), "\n") {
		t.Error("a line break stands after it, which was not there")
	}
}

var zone = regexp.MustCompile(`"time_zone":"[^"]*"`)

// One of interface 2 is given the envelope on a line, with nestbox's own program first in
// PATH, so that it can answer by it; one of interface 1 has the PATH it had.
func TestTheProgramOfAReportIsGivenWhatItsInterfaceSays(t *testing.T) {
	t.Parallel()
	w := &world{t: t}
	w.Harness = coretest.New(t, coretest.Options{Folders: []string{"web"}, HostClock: true}, &keeps{w}, &parts{}, reports.New())
	w.Settle()
	for number, name := range map[int]string{interface1: "former", interface2: "ship"} {
		w.program(name, number, `cat > "$NESTBOX_EXT_DATA/got"; printf %s "$PATH" > "$NESTBOX_EXT_DATA/path"`)
	}
	read := func(name, file string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(w.Layout.ExtensionData(name), file))
		if err != nil {
			t.Fatal(err, w.state(name))
		}
		return string(b)
	}
	if e, refused := envelope.Decode([]byte(read("ship", "got"))); refused != nil || e.Type != "report" || len(e.Body.(*envelope.Report).Usage.Rows) != 2 {
		t.Errorf("interface 2: %+v, %v", e, refused)
	}
	if !strings.HasPrefix(read("former", "got"), `{"schema":1,"kind":"report",`) {
		t.Errorf("interface 1: %.80s", read("former", "got"))
	}
	own, had := filepath.Dir(w.Layout.Bin()), os.Getenv("PATH")
	if got := read("ship", "path"); got != own+":"+had {
		t.Errorf("the PATH of interface 2: %s", got)
	}
	if got := read("former", "path"); got != had {
		t.Errorf("the PATH of interface 1: %s", got)
	}
}

// keeps is the world without its parts: it only keeps the core.
type keeps struct{ w *world }

func (*keeps) Name() string              { return "keeps" }
func (*keeps) Declare(*decl.Decl)        {}
func (k *keeps) Start(c core.Core) error { k.w.c = c; return nil }

const (
	interface1 = 1
	interface2 = 2
)

// program installs an extension of an interface whose report runs a script, with the
// report on, as the command line does, and tells the warden.
func (w *world) program(name string, number int, script string) {
	w.t.Helper()
	dir := filepath.Join(w.Layout.Home, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	for file, text := range map[string]string{manifest.File: strings.Replace(extdir.Head(name, "1.0.0", "b"), extdir.Interface, `"interface": `+strconv.Itoa(number), 1) +
		`, "report": {"every": "1h", "run": ["sh", "./take.sh"]}}`, "take.sh": script + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
	c := manifest.ReportChoice{On: true, Every: time.Hour}
	if err := coretest.SaveExtension(w.Layout, name, extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: dir}, Report: &c}); err != nil {
		w.t.Fatal(err)
	}
	w.changed(name)
}
