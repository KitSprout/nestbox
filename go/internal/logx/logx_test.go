package logx_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
)

var t0 = time.Date(2026, 12, 12, 10, 0, 0, 123_456_789, time.UTC)

func newLogger(comp string) (*logx.Logger, *logtest.Sink, *clocktest.Fake, *logx.Levels) {
	sink := &logtest.Sink{}
	clk := clocktest.New(t0)
	lv := logx.NewLevels()
	return logx.New(sink, clk, lv, comp), sink, clk, lv
}

func decode(t *testing.T, r logx.Record) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(logx.Encode(r), &m); err != nil {
		t.Fatalf("record is not one JSON object: %v", err)
	}
	return m
}

func TestRecordFormat(t *testing.T) {
	log, sink, _, _ := newLogger("online")
	log.WithCID("01JCID").WithFolder("web").WithSession("cse_1").WithPID(42).
		Info("restart", "Restarted the service.", slog.String("spec", "abc"), slog.Int("bytes", 7))
	recs := sink.Records()
	if len(recs) != 1 {
		t.Fatalf("records %d", len(recs))
	}
	line := logx.Encode(recs[0])
	if strings.Count(string(line), "\n") != 1 || !strings.HasSuffix(string(line), "}\n") {
		t.Fatalf("not one line: %q", line)
	}
	m := decode(t, recs[0])
	want := map[string]any{"v": float64(1), "t": "2026-12-12T10:00:00.123Z", "lvl": "info", "comp": "online",
		"op": "restart", "msg": "Restarted the service.", "cid": "01JCID", "folder": "web", "session": "cse_1",
		"pid": float64(42), "spec": "abc", "bytes": float64(7)}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v (record %s)", k, m[k], v, line)
		}
	}
	for _, absent := range []string{"code", "err", "dur_ms", "kind"} {
		if _, ok := m[absent]; ok {
			t.Errorf("%s present on a plain info record: %s", absent, line)
		}
	}
	if !strings.HasPrefix(string(line), `{"v":1,"t":`) {
		t.Errorf("fields out of order: %s", line)
	}
}

func TestWarningsAndErrorsCarryAReasonCode(t *testing.T) {
	log, sink, _, _ := newLogger("fsx")
	log.Warn("write", "shared_file_changed", "The file changed while it was written.")
	inner := logx.Code(errors.New("permission denied"), "not_writable")
	log.Error("write", fmt.Errorf("writing settings: %w", inner), "Could not write the file.")
	log.Error("write", errors.New("plain failure"), "Something failed.")
	log.WarnErr("read", logx.Code(errors.New("gone"), "missing"), "The file is gone.")
	recs := sink.Records()
	if recs[0].Level != logx.Warn || recs[0].Code != "shared_file_changed" {
		t.Errorf("warn: %+v", recs[0])
	}
	if recs[1].Code != "not_writable" || recs[1].Err != "writing settings: permission denied" {
		t.Errorf("error: code %q err %q; want the first code and the outermost text", recs[1].Code, recs[1].Err)
	}
	if recs[2].Code != logx.CodeUnknown {
		t.Errorf("an error without a code: %q", recs[2].Code)
	}
	if recs[3].Level != logx.Warn || recs[3].Code != "missing" || recs[3].Err != "gone" {
		t.Errorf("warn with error: %+v", recs[3])
	}
	if got := sink.Find("fsx", "write", "not_writable", ""); len(got) != 1 {
		t.Errorf("Find by code: %d records", len(got))
	}
}

func TestCodesInTheErrorChain(t *testing.T) {
	if logx.Code(nil, "x") != nil {
		t.Fatal("Code(nil) is not nil")
	}
	base := errors.New("base")
	err := fmt.Errorf("outer: %w", logx.Code(fmt.Errorf("mid: %w", logx.Code(base, "inner_code")), "outer_code"))
	if got := logx.CodeOf(err); got != "outer_code" {
		t.Errorf("CodeOf = %q, want the first code in the chain", got)
	}
	if !errors.Is(err, base) {
		t.Error("a coded error does not unwrap to its cause")
	}
	if err.Error() != "outer: mid: base" {
		t.Errorf("text %q", err.Error())
	}
	if logx.CodeOf(base) != "" {
		t.Error("an error without a code has one")
	}
}

func TestDebugRecordsFollowTheSelectors(t *testing.T) {
	log, sink, clk, lv := newLogger("online")
	log.Debug("judge", "Judged.")
	if len(sink.Records()) != 0 {
		t.Fatal("debug written with no selector")
	}
	lv.Set([]string{"online"}, nil)
	log.Debug("judge", "Judged.")
	lv.Set([]string{"folder:web"}, nil)
	log.Debug("judge", "Other folder.")
	log.WithFolder("web").Debug("judge", "This folder.")
	lv.Set(nil, []ipc.DebugSelector{{Selector: "*", Until: t0.Add(time.Minute)}})
	log.WithComp("hook").Debug("signal", "Any component while the switch is on.")
	clk.Advance(time.Minute)
	log.Debug("judge", "After the switch ended.")
	var msgs []string
	for _, r := range sink.Records() {
		msgs = append(msgs, r.Msg)
	}
	if got := strings.Join(msgs, "|"); got != "Judged.|This folder.|Any component while the switch is on." {
		t.Fatalf("debug records: %s", got)
	}
	log.Info("start", "Info always.")
	if len(sink.Records()) != 4 {
		t.Fatal("an info record was dropped")
	}
}

func TestDebugSelectorShapes(t *testing.T) {
	for _, s := range []string{"*", "online", "core", "folder:web", "folder:my-app"} {
		if err := logx.CheckSelector(s); err != nil {
			t.Errorf("%q refused: %v", s, err)
		}
	}
	for _, s := range []string{"", "folder:", "Online", "folder:Bad Name", "a b"} {
		if logx.CheckSelector(s) == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

type loginCode struct {
	Code logx.Secret `json:"code"`
	Seen int         `json:"seen"`
}

type hookSignal struct {
	Event string
	Input []byte
}

// LogValue keeps only the event name and the input's size, never the input.
func (s hookSignal) LogValue() slog.Value {
	return slog.GroupValue(slog.String("event", s.Event), slog.Int("bytes", len(s.Input)))
}

func TestSecretsAndContentAreNeverLogged(t *testing.T) {
	log, sink, _, _ := newLogger("login")
	secret := logx.Secret("ABCD-1234")
	log.Info("renew", "Renewal code received.",
		slog.Any("value", secret),
		slog.Any("payload", loginCode{Code: secret, Seen: 1}),
		slog.String("token", "tok-123"), slog.String("Password", "pw"), slog.String("cookie", "c"),
		slog.Group("http", slog.String("authorization", "Bearer x"), slog.String("status", "200")),
		slog.String("secret", "s"),
		slog.Any("signal", hookSignal{Event: "Stop", Input: []byte(`{"prompt":"private words"}`)}),
	)
	line := string(logx.Encode(sink.Records()[0]))
	for _, leak := range []string{"ABCD-1234", "tok-123", `"pw"`, "Bearer", `"c"`, `"s"`, "private words"} {
		if strings.Contains(line, leak) {
			t.Errorf("%s leaked into %s", leak, line)
		}
	}
	for _, kept := range []string{`"value":"[redacted]"`, `"code":"[redacted]"`, `"status":"200"`, `"event":"Stop"`, `"bytes":26`} {
		if !strings.Contains(line, kept) {
			t.Errorf("missing %s in %s", kept, line)
		}
	}
	if fmt.Sprint(secret) != "[redacted]" || fmt.Sprintf("%#v", secret) != "[redacted]" || secret.Reveal() != "ABCD-1234" {
		t.Error("Secret formats or reveals wrongly")
	}
	log.Warn("renew", "renew_failed", "Renewal failed.")
	if sink.Records()[1].Code != "renew_failed" {
		t.Error("the reason code was dropped with the sensitive names")
	}
}

func TestSpanRecords(t *testing.T) {
	log, sink, _, _ := newLogger("core")
	log.WithCID("c1").WithFolder("web").Span("rollout.switch", 1500*time.Millisecond, nil)
	log.Span("backup.run", 20*time.Millisecond, logx.Code(errors.New("disk full"), "disk_full"))
	ok := decode(t, sink.Records()[0])
	if ok["kind"] != "span" || ok["dur_ms"] != float64(1500) || ok["ok"] != true || ok["op"] != "rollout.switch" ||
		ok["cid"] != "c1" || ok["folder"] != "web" {
		t.Errorf("span %v", ok)
	}
	failed := decode(t, sink.Records()[1])
	if failed["ok"] != false || failed["code"] != "disk_full" || failed["lvl"] != "info" {
		t.Errorf("failed span %v", failed)
	}
}

func TestRecordsReadBack(t *testing.T) {
	log, sink, _, _ := newLogger("keeper")
	log.WithPID(9).Error("start", logx.Code(errors.New("no such file"), "exe_missing"), "Start failed.",
		slog.String("version", "2.1.5"), slog.Duration("wait", 2*time.Second))
	line := logx.Encode(sink.Records()[0])
	r, err := logx.Decode(line)
	if err != nil {
		t.Fatal(err)
	}
	if r.Comp != "keeper" || r.Op != "start" || r.Level != logx.Error || r.Code != "exe_missing" || r.PID != 9 ||
		!r.T.Equal(t0.Truncate(time.Millisecond)) || r.Attr("version") != "2.1.5" || r.Attr("wait") != "2s" {
		t.Fatalf("read back %+v", r)
	}
	if _, err := logx.Decode([]byte(`{"v":1,"t":"bad"}`)); err == nil {
		t.Fatal("a bad time was accepted")
	}
	if _, err := logx.Decode([]byte(`nope`)); err == nil {
		t.Fatal("non-JSON was accepted")
	}
}

func TestCorrelationIDs(t *testing.T) {
	a := logx.NewCID(t0)
	b := logx.NewCID(t0.Add(time.Millisecond))
	if len(a) != 26 || !logx.ValidCID(a) || a == b || a > b {
		t.Fatalf("cids %q %q", a, b)
	}
	if logx.ValidCID("not-a-cid") || logx.ValidCID(strings.Repeat("Z", 26)) {
		t.Fatal("ValidCID accepted a bad id")
	}
}

func TestANilLoggerDoesNothing(t *testing.T) {
	var nilLog *logx.Logger
	nilLog.Warn("x", "y", "z")
	nilLog.WithFolder("web").Info("x", "y")
}

func TestTheDebugSwitchFileRoundTrips(t *testing.T) {
	in := []ipc.DebugSelector{{Selector: "hook", Until: t0.Add(time.Hour)}, {Selector: "folder:web"}}
	b := logx.EncodeSwitch(in)
	if !strings.HasPrefix(string(b), `{"v":1,`) {
		t.Fatalf("file %s", b)
	}
	out, err := logx.DecodeSwitch(b)
	if err != nil || len(out) != 2 || out[0].Selector != "hook" || !out[0].Until.Equal(t0.Add(time.Hour)) || !out[1].Until.IsZero() {
		t.Fatalf("decoded %+v %v", out, err)
	}
	if _, err := logx.DecodeSwitch([]byte(`{"v":1,"debug":[{"selector":"Bad Name"}]}`)); err == nil {
		t.Fatal("a bad selector was accepted")
	}
	if _, err := logx.DecodeSwitch([]byte(`garbage`)); err == nil {
		t.Fatal("garbage was accepted")
	}
}

// A folder, session or process given as an attribute is the record's
// own field, so a reader finds it under one name; an attribute that would
// replace a different value keeps its prefix.
func TestAFolderGivenAsAnAttributeIsTheRecordsFolder(t *testing.T) {
	log, sink, _, _ := newLogger("core")
	log.Info("core.wait", "an action waits", "folder", "docs", "session", "cse_1", "pid", 42)
	log.WithFolder("web").Info("core.wait", "two folders", "folder", "docs")
	recs := sink.Records()
	m := decode(t, recs[0])
	if m["folder"] != "docs" || m["session"] != "cse_1" || m["pid"] != float64(42) || m["attr_folder"] != nil || m["attr_pid"] != nil {
		t.Errorf("record %s", logx.Encode(recs[0]))
	}
	if m := decode(t, recs[1]); m["folder"] != "web" || m["attr_folder"] != "docs" {
		t.Errorf("record %s", logx.Encode(recs[1]))
	}
}
