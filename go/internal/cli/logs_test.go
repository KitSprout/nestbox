package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

var logsNow = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

// logsDecls is what the resources module declares for the log commands.
func logsDecls() []*decl.Decl {
	d := decl.New("logs")
	d.Op(decl.Op{Name: "logs", Kind: decl.Query, Args: struct {
		Selector string `json:"selector"`
		For      string `json:"for"`
	}{}})
	d.Command(
		decl.Command{Name: "logs", Kind: decl.CommandQuery, Op: "logs", Group: "diagnostics",
			Synopsis: "nestbox logs [--comp <name>] [--folder <name>] [--level <level>] [--since <time>] [--cid <id>] [--json] [--debug <selector> --for <duration>]",
			Help:     "Read the logs.",
			Flags: []decl.Flag{{Name: "comp", Value: "name"}, {Name: "folder", Value: "short"}, {Name: "level", Value: "level"},
				{Name: "since", Value: "time"}, {Name: "limit", Value: "n"}, {Name: "cid", Value: "id"}, {Name: "debug", Value: "selector"}, {Name: "for", Value: "duration"}}},
		decl.Command{Name: "diag perf", Kind: decl.CommandQuery, Group: "diagnostics", Synopsis: "nestbox diag perf [--since <duration>] [--op <name>]",
			Help:  "Timings.",
			Flags: []decl.Flag{{Name: "since", Value: "duration"}, {Name: "op", Value: "name"}}},
		decl.Command{Name: "diag bundle", Kind: decl.CommandQuery, Group: "diagnostics", Synopsis: "nestbox diag bundle", Help: "Archive."},
	)
	return []*decl.Decl{d}
}

type logWorld struct {
	t   *testing.T
	lay layout.Layout
	clk *clocktest.Fake
}

func newLogWorld(t *testing.T) *logWorld {
	t.Helper()
	l, err := layout.New(layout.Linux, t.TempDir(), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(l.Logs(), 0o700); err != nil {
		t.Fatal(err)
	}
	return &logWorld{t: t, lay: l, clk: clocktest.New(logsNow)}
}

func (w *logWorld) write(path string, recs ...logx.Record) {
	w.t.Helper()
	var b bytes.Buffer
	for _, r := range recs {
		b.Write(logx.Encode(r))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *logWorld) run(client Client, args ...string) result {
	w.t.Helper()
	var out, errOut safeBuffer
	code := Run(Env{Decls: logsDecls(), Client: client, Stdout: &out, Stderr: &errOut, Zone: time.UTC, Clock: w.clk,
		Layout: w.lay, Version: "1.2.3", OutDir: w.t.TempDir()}, args)
	return result{code, out.String(), errOut.String()}
}

func at(min int) time.Time { return logsNow.Add(-time.Duration(min) * time.Minute) }

func (w *logWorld) seed() {
	w.write(w.lay.WardenLog(),
		logx.Record{T: at(50), Level: logx.Info, Comp: "core", Op: "warden.start", Msg: "Started."},
		logx.Record{T: at(30), Level: logx.Warn, Comp: "online", Op: "online.restart", Msg: "Restarting.", Folder: "web", Code: "crash", CID: "CID1"},
		logx.Record{T: at(10), Level: logx.Error, Comp: "online", Op: "online.start", Msg: "Failed.", Folder: "api", Code: "no_exe", Err: "a: b: c"})
	w.write(w.lay.KeeperLog(),
		logx.Record{T: at(40), Level: logx.Info, Comp: "keeper", Op: "keeper.spawn", Msg: "Spawned.", PID: 77},
		logx.Record{T: at(20), Level: logx.Debug, Comp: "keeper", Op: "keeper.tick", Msg: "Tick."})
	w.write(filepath.Join(w.lay.Logs(), "warden-20261212T100000.000Z.jsonl"),
		logx.Record{T: at(90), Level: logx.Info, Comp: "core", Op: "warden.old", Msg: "Before the rotation."})
}

func TestLogsMergesTheChannelsInTimeOrderOneLineEach(t *testing.T) {
	w := newLogWorld(t)
	w.seed()
	res := w.run(nil, "logs")
	if res.code != 0 {
		t.Fatalf("%+v", res)
	}
	lines := strings.Split(strings.TrimSpace(res.out), "\n")
	if len(lines) != 6 {
		t.Fatalf("%d lines:\n%s", len(lines), res.out)
	}
	order := []string{"  before the rotation", "  started", "  spawned", "  restarting", "  tick", "  failed"}
	for i, want := range order {
		if !strings.Contains(lines[i], want) {
			t.Errorf("line %d = %q, want %q", i, lines[i], want)
		}
	}
	contains(t, "the warning", lines[3], "WARN", "online", "online.restart", "web", "code=crash", "cid=CID1")
	contains(t, "the error", lines[5], "ERROR", `err="a: b: c"`)
	contains(t, "the keeper line", lines[2], "pid=77")
	contains(t, "a time", lines[1], "2026-12-12 11:10:00.000")
}

func TestLogsFiltersByComponentFolderLevelAndCorrelationId(t *testing.T) {
	w := newLogWorld(t)
	w.seed()
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"logs", "--comp", "keeper"}, []string{"  spawned", "  tick"}},
		{[]string{"logs", "--folder", "web"}, []string{"  restarting"}},
		{[]string{"logs", "--folder", "api"}, []string{"  failed"}},
		{[]string{"logs", "--level", "warn"}, []string{"  restarting", "  failed"}},
		{[]string{"logs", "--level", "error"}, []string{"  failed"}},
		{[]string{"logs", "--cid", "CID1"}, []string{"  restarting"}},
		{[]string{"logs", "--since", "35m"}, []string{"  restarting", "  tick", "  failed"}},
		{[]string{"logs", "--since", "1d"}, []string{"  before the rotation", "  started", "  spawned", "  restarting", "  tick", "  failed"}},
		{[]string{"logs", "--since", "2026-12-12T11:25:00Z"}, []string{"  restarting", "  tick", "  failed"}},
		{[]string{"logs", "--comp", "online", "--level", "error"}, []string{"  failed"}},
	}
	for _, c := range cases {
		res := w.run(nil, c.args...)
		var got []string
		for _, l := range strings.Split(strings.TrimSpace(res.out), "\n") {
			for _, m := range []string{"  before the rotation", "  started", "  spawned", "  restarting", "  tick", "  failed"} {
				if strings.Contains(l, m) {
					got = append(got, m)
				}
			}
		}
		if res.code != 0 || strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%v: code %d got %v want %v (%s)", c.args, res.code, got, c.want, res.err)
		}
	}
}

func TestLogsBadFilterValuesAreUsageErrors(t *testing.T) {
	w := newLogWorld(t)
	for _, args := range [][]string{{"logs", "--level", "loud"}, {"logs", "--since", "yesterday-ish"}, {"logs", "--debug", "online"},
		{"logs", "--for", "5m"}, {"logs", "a", "b"}} {
		if res := w.run(nil, args...); res.code != api.ExitUsage {
			t.Errorf("%v: code %d %q", args, res.code, res.err)
		}
	}
}

func TestLogsJSONPrintsTheRecordsAsTheyAreWritten(t *testing.T) {
	w := newLogWorld(t)
	w.seed()
	res := w.run(nil, "logs", "--json", "--level", "error")
	lines := strings.Split(strings.TrimSpace(res.out), "\n")
	if len(lines) != 1 {
		t.Fatalf("%q", res.out)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil || m["op"] != "online.start" || m["code"] != "no_exe" {
		t.Fatalf("%v %v", err, m)
	}
}

func TestLogsSkipsLinesItCannotRead(t *testing.T) {
	w := newLogWorld(t)
	good := logx.Encode(logx.Record{T: at(5), Level: logx.Info, Comp: "core", Op: "a.b", Msg: "Fine."})
	if err := os.WriteFile(w.lay.WardenLog(), append([]byte("not json\n{\"t\":5}\n"), good...), 0o600); err != nil {
		t.Fatal(err)
	}
	res := w.run(nil, "logs")
	if res.code != 0 || !strings.Contains(res.out, "  fine") || strings.Count(res.out, "\n") != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestLogsJSONKeepsOnlyTheFieldsNamed(t *testing.T) {
	w := newLogWorld(t)
	w.seed()
	res := w.run(nil, "logs", "--json", "--limit", "1", "--fields", "lvl,msg,none")
	var got map[string]any
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || len(got) != 2 || got["lvl"] == nil || got["msg"] == nil {
		t.Errorf("%v %q", err, res.out)
	}
}

func TestLogsWithNoRecordSaysSoAndItsJSONIsEmpty(t *testing.T) {
	l, _ := layout.New(layout.Linux, t.TempDir(), func(string) string { return "" })
	var out, errOut safeBuffer
	code := Run(Env{Decls: logsDecls(), Stdout: &out, Stderr: &errOut, Layout: l}, []string{"logs"})
	if code != 0 || out.String() != "" || errOut.String() != "No log records.\n" {
		t.Fatalf("%d %q %q", code, out.String(), errOut.String())
	}
	out = safeBuffer{}
	if code := Run(Env{Decls: logsDecls(), Stdout: &out, Stderr: &errOut, Layout: l}, []string{"logs", "--json"}); code != 0 || out.String() != "" {
		t.Fatalf("--json: %d %q", code, out.String())
	}
}

func TestLogsDebugAsksTheWardenForTheSwitch(t *testing.T) {
	w := newLogWorld(t)
	var got api.Request
	c := clientFunc(func(req api.Request) (api.Response, error) {
		got = req
		return api.Response{V: 1, OK: true, Data: json.RawMessage(`{"selector":"online","until":"2026-12-12T12:10:00Z","active":[{"selector":"online","until":"2026-12-12T12:10:00Z"}]}`)}, nil
	})
	res := w.run(c, "logs", "--debug", "online", "--for", "10m")
	if res.code != 0 || got.Op != "logs" {
		t.Fatalf("%+v %+v", res, got)
	}
	var a map[string]string
	if err := json.Unmarshal(got.Args, &a); err != nil || a["selector"] != "online" || a["for"] != "10m" {
		t.Fatalf("args %s", got.Args)
	}
	contains(t, "the answer", res.out, "online", "12:10")
}

func TestLogsDebugWithNoWardenSaysSo(t *testing.T) {
	w := newLogWorld(t)
	c := clientFunc(func(api.Request) (api.Response, error) {
		return api.Response{}, &api.Error{Code: CodeWardenDown, Message: "The warden is not running.", Exit: api.ExitWardenDown}
	})
	if res := w.run(c, "logs", "--debug", "online", "--for", "10m"); res.code != api.ExitWardenDown {
		t.Fatalf("%+v", res)
	}
}

// requestRec is the timing record of one request of the kind op.
func requestRec(min int, op string, d time.Duration, fail bool) logx.Record {
	r := logx.Record{T: at(min), Level: logx.Info, Comp: "core", Op: "core.request", Kind: logx.KindSpan, Dur: d, Msg: "Timing."}
	r.Attrs = []slog.Attr{slog.Bool("ok", !fail), slog.String("op", op)}
	if fail {
		r.Code, r.Err = "boom", "boom"
	}
	return r
}

func TestDiagPerfSummarisesEachKindOfRequestTheSlowestFirst(t *testing.T) {
	w := newLogWorld(t)
	var recs []logx.Record
	for i := 1; i <= 100; i++ {
		recs = append(recs, requestRec(30, "status", time.Duration(i)*100*time.Microsecond, i%10 == 0))
	}
	recs = append(recs, requestRec(30, "usage", 1200*time.Millisecond, false), requestRec(300, "status", 9999*time.Millisecond, false))
	w.write(w.lay.WardenLog(), recs...)
	res := w.run(nil, "diag", "perf", "--since", "2h")
	if res.code != 0 {
		t.Fatalf("%+v", res)
	}
	var rows [][]string
	for l := range strings.Lines(res.out) {
		rows = append(rows, strings.Fields(l))
	}
	want := [][]string{{"OPERATION", "COUNT", "FAILED", "P50", "P95", "P99", "MAX"},
		{"usage", "1", "0.0%", "1200ms", "1200ms", "1200ms", "1200ms"},
		{"status", "100", "10.0%", "5.00ms", "9.50ms", "9.90ms", "10ms"}}
	if !slices.EqualFunc(rows, want, slices.Equal[[]string]) {
		t.Errorf("printed\n%s\nwant %q", res.out, want)
	}
	one := w.run(nil, "diag", "perf", "--op", "usage")
	contains(t, "the one asked for", one.out, "usage")
	lacks(t, "another one", one.out, "status")
	js := w.run(nil, "diag", "perf", "--json", "--since", "2h")
	var got []logx.PerfRow
	if err := json.Unmarshal([]byte(js.out), &got); err != nil || len(got) != 2 || got[1].Op != "status" ||
		got[1].Count != 100 || got[1].Failures != 10 || got[1].P50Ms != 5 {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestDiagPerfWithNoTimingsSaysSo(t *testing.T) {
	w := newLogWorld(t)
	res := w.run(nil, "diag", "perf")
	if res.code != 0 || !strings.Contains(res.out, "No timing records") {
		t.Fatalf("%+v", res)
	}
}

func TestLogsTakesTheFolderOnlyAsAnOptionAndNamesTheOldFormOtherwise(t *testing.T) {
	w := newLogWorld(t)
	w.seed()
	res := w.run(nil, "logs", "api")
	if res.code != api.ExitUsage || res.out != "" || strings.Count(res.err, "\n") != 2 ||
		!strings.Contains(res.err, "nestbox logs --folder <name>") {
		t.Errorf("logs api: %+v", res)
	}
	if res = w.run(nil, "logs", "--comp", "keeper", "web"); res.code != api.ExitUsage ||
		!strings.Contains(res.err, "nestbox logs --folder <name>") {
		t.Errorf("logs --comp keeper web: %+v", res)
	}
}

func (w *logWorld) many(n int) {
	var recs []logx.Record
	for i := 0; i < n; i++ {
		recs = append(recs, logx.Record{T: at(300 - i/2), Level: logx.Info, Comp: "online", Op: "online.tick", Msg: fmt.Sprintf("record %03d", i)})
	}
	recs = append(recs, logx.Record{T: at(1), Level: logx.Info, Comp: "core", Op: "core.request", Kind: logx.KindSpan, Dur: time.Millisecond, Msg: "Timing."})
	w.write(w.lay.WardenLog(), recs...)
}

func TestLogsShowsTheLastHundredRecordsUnlessSinceOrLimitIsGivenAndLeavesOutTimingRecords(t *testing.T) {
	w := newLogWorld(t)
	w.many(250)
	res := w.run(nil, "logs")
	lines := strings.Split(strings.TrimSpace(res.out), "\n")
	if res.code != 0 || len(lines) != 100 || !strings.Contains(lines[99], "record 249") || !strings.Contains(lines[0], "record 150") ||
		strings.Contains(res.out, "  timing") || res.err != "... 150 more (--limit 0 for all)\n" {
		t.Fatalf("%d lines, err %q:\n%s", len(lines), res.err, res.out)
	}
	if res = w.run(nil, "logs", "--limit", "0"); strings.Count(res.out, "\n") != 250 || res.err != "" {
		t.Errorf("--limit 0: %d lines, err %q", strings.Count(res.out, "\n"), res.err)
	}
	if res = w.run(nil, "logs", "--limit", "5"); strings.Count(res.out, "\n") != 5 || !strings.Contains(res.out, "record 249") {
		t.Errorf("--limit 5: %q", res.out)
	}
	if res = w.run(nil, "logs", "--since", "24h"); strings.Count(res.out, "\n") != 250 {
		t.Errorf("--since is not cut: %d lines", strings.Count(res.out, "\n"))
	}
	if res = w.run(nil, "logs", "--comp", "core"); !strings.Contains(res.out, "  timing") {
		t.Errorf("--comp core does not show the timing records: %q", res.out)
	}
}

func TestALogLineShowsALargeNumberInFull(t *testing.T) {
	r, err := logx.Decode(logx.Encode(logx.Record{T: at(1), Level: logx.Info, Comp: "resources", Op: "resources.sweep",
		Msg: "the sweep ran", Attrs: []slog.Attr{slog.Int64("warden_rss_bytes", 24739840), slog.Float64("share", 0.25)}}))
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "the line", logLine(r, time.UTC), " warden_rss_bytes=24739840")
	contains(t, "the line", logLine(r, time.UTC), " share=0.25")
}

func TestATimingRecordsLineShowsItsTimeInMilliseconds(t *testing.T) {
	for d, want := range map[time.Duration]string{412 * time.Microsecond: " dur=0.41ms", 12 * time.Millisecond: " dur=12ms"} {
		if l := logLine(requestRec(1, "status", d, false), time.UTC); !strings.Contains(l, want) {
			t.Errorf("%v: %q, want %q in it", d, l, want)
		}
	}
}

// A log line is read whole: a long hash is not cut, a value with a space is
// quoted so it reads on its own, and the message is written as every other
// line of the program, in lower case without a final period.
func TestALogLineKeepsEveryValueWholeAndReadable(t *testing.T) {
	hash := strings.Repeat("30c0c5246", 8)[:64]
	r := logx.Record{T: time.Date(2026, 12, 16, 11, 22, 56, 0, time.UTC), Level: logx.Info, Comp: "keeper",
		Op: "service.start", Folder: "docs", Msg: "The service started.", PID: 2884,
		Attrs: []slog.Attr{slog.String("spec_id", hash), slog.String("by", "terminal (pid 7)")}}
	want := "2026-12-16 11:22:56.000  INFO   keeper     service.start [docs]  the service started  pid=2884 spec_id=" + hash +
		` by="terminal (pid 7)"`
	if line := logLine(r, time.UTC); line != want {
		t.Errorf("line\n%q\nwant\n%q", line, want)
	}
}
