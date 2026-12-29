package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
)

// reportWarden answers what the commands ask of the warden about reports.
type reportWarden struct {
	down    bool
	changed []string
	tried   extension.ReportTried
	asked   int
	since   []string
	sent    []extension.ReportSendArgs
	hold    chan struct{} // when set, the outcome comes once it is closed
}

func (w *reportWarden) Call(req api.Request) (api.Response, error) {
	if w.down {
		return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "The nestbox warden is not running."}
	}
	switch req.Op {
	case extension.OpServiceStop:
		return api.Reply(struct{}{})
	case extension.OpChanged:
		var a extension.ChangedArgs
		_ = req.DecodeArgs(&a)
		w.changed = append(w.changed, a.Extension)
		return api.Reply(struct{}{})
	case extension.OpReportTried:
		if w.hold != nil {
			<-w.hold
		}
		w.asked++
		return api.Reply(w.tried)
	case extension.OpReport:
		var a extension.ReportArgs
		_ = req.DecodeArgs(&a)
		w.since = append(w.since, a.Since)
		return api.Reply(map[string]any{"schema": 1, "kind": "report"})
	case extension.OpReportSend:
		var a extension.ReportSendArgs
		_ = req.DecodeArgs(&a)
		w.sent = append(w.sent, a)
		return api.Reply(w.tried)
	}
	return api.Fail(&api.Error{Code: api.CodeUnknownOp, Exit: api.ExitError, Message: "unknown " + req.Op}), nil
}

var shipManifest = extdir.Head("ship", "1.0.0", "send the report") + `, "report": {"every": "1h", "run": ["sh"]}}`

func reportDecls() []*decl.Decl {
	ds := extensionDecls()
	line := func(text string) func(json.RawMessage, decl.Out) error {
		return func(_ json.RawMessage, o decl.Out) error { o.Line(0, 0, text); return nil }
	}
	ds[0].Command(decl.Command{Name: "report", Synopsis: "nestbox report [--since <time>]", Kind: decl.CommandQuery, Op: extension.OpReport,
		Flags: []decl.Flag{{Name: "since", Value: "time"}}, Render: line("the report")},
		decl.Command{Name: "report send", Synopsis: "nestbox report send <extension> [--since <time>]", Kind: decl.CommandAction, Op: extension.OpReportSend,
			Flags: []decl.Flag{{Name: "since", Value: "time"}}, Render: line("sent")})
	return ds
}

func shipping(t *testing.T) (console.Env, *reportWarden) {
	t.Helper()
	env := demo(t, nil)
	w := &reportWarden{tried: extension.ReportTried{Taken: true}}
	env.Client, env.Decls = listing{lay: env.Layout, next: w}, reportDecls()
	writeExtension(t, env.Layout.Home, "ship", shipManifest, nil)
	return env, w
}

func choiceOf(t *testing.T, env console.Env, name string) *manifest.ReportChoice {
	t.Helper()
	x, err := extension.Open(env.Layout, manifest.ThisHost("0.4.0"), name)
	if err != nil {
		t.Fatal(err)
	}
	return x.Record.Report
}

func TestAddWithAReportSaysWhatGoesOutAndHowTheFirstEnded(t *testing.T) {
	env, w := shipping(t)
	code, out, errOut := inMenu(env, enter, "extensions", "add", "./ship")
	if code != 0 || !strings.Contains(out, "Gets a report every 1h and sends it where it likes") ||
		!strings.Contains(out, "ship was added.\n") || !strings.HasSuffix(out, "Its first report was taken.\n") {
		t.Fatalf("add: %d %q\n%s", code, errOut, out)
	}
	c := choiceOf(t, env, "ship")
	if c == nil || !c.On || c.Every != time.Hour || clock.Real().Now().Sub(c.From) < 7*24*time.Hour || strings.Join(w.changed, " ") != "ship" {
		t.Fatalf("the record %+v, told %v", c, w.changed)
	}
	// Changing the interval of one that is taken waits for nothing.
	asked := w.asked
	other := enter + down + enter + "\x7f\x7f6h" + enter + down + enter
	if code, out, _ := inMenu(env, other, "extensions", "set", "ship"); code != 0 || !strings.HasSuffix(out, "ship was changed.\n") ||
		strings.Contains(out, "sends it where it likes") || w.asked != asked || len(w.changed) != 2 {
		t.Fatalf("another interval: %d, asked %d, told %v\n%s", code, w.asked-asked, w.changed, out)
	}
	if n := choiceOf(t, env, "ship"); n.Every != 6*time.Hour || !n.From.Equal(c.From) {
		t.Fatalf("after set: %+v", n)
	}
	// Turned off, nothing is waited for; turned on, the line is there again.
	if code, out, _ := inMenu(env, enter+down+down+enter+down+enter, "extensions", "set", "ship"); code != 0 || choiceOf(t, env, "ship").On || w.asked != asked {
		t.Fatalf("turned off: %d\n%s", code, out)
	}
	at := clock.Real().Now().Add(time.Minute)
	w.tried = extension.ReportTried{Reason: "no route", NextAt: &at}
	code, out, _ = inMenu(env, enter+up+up+enter+down+enter, "extensions", "set", "ship")
	if code != 0 || !strings.Contains(out, "Gets a report every 6h and sends it where it likes") || !choiceOf(t, env, "ship").On ||
		!strings.Contains(out, "Its first report was not taken: no route; nestbox tries again at "+at.In(env.Zone).Format("2006-01-02 15:04")) {
		t.Fatalf("turned on again: %d\n%s", code, out)
	}
	// One that was not taken is tried after any change, and waited for.
	if err := extension.NoteReport(env.Layout, "ship", extension.ReportNote{Reason: "no route"}); err != nil {
		t.Fatal(err)
	}
	w.tried = extension.ReportTried{Taken: true}
	if code, out, _ := inMenu(env, down+enter, "extensions", "set", "ship"); code != 0 || !strings.HasSuffix(out, "Its report was taken.\n") {
		t.Fatalf("a correction: %d\n%s", code, out)
	}
}

func TestAReportIsTurnedOnWithTheWardenAwayAndCtrlCEndsTheWaitingOnly(t *testing.T) {
	env, w := shipping(t)
	w.down = true
	if code, out, errOut := inMenu(env, enter, "extensions", "add", "./ship"); code != 0 || !strings.Contains(out, "ship was added.") ||
		!strings.HasSuffix(out, "nestbox does not answer now; its first report goes out once nestbox runs.\n") || !choiceOf(t, env, "ship").On {
		t.Fatalf("the warden away: %d %q\n%s", code, errOut, out)
	}
	env2, w2 := shipping(t)
	w2.hold = make(chan struct{})
	defer close(w2.hold)
	sig := make(chan os.Signal, 1)
	sig <- os.Interrupt
	env2.Signals = func() (<-chan os.Signal, func()) { return sig, func() {} }
	if code, out, _ := inMenu(env2, enter, "extensions", "add", "./ship"); code != 0 ||
		!strings.HasSuffix(out, "Not waited for; 'nestbox extensions' shows whether its report was taken.\n") || !choiceOf(t, env2, "ship").On {
		t.Fatalf("interrupted: %d\n%s", code, out)
	}
}

func TestReportShowsWhichExtensionsGetItAndSendSaysHowItEnded(t *testing.T) {
	env, w := shipping(t)
	if code, _, errOut := inMenu(env, enter, "extensions", "add", "./ship"); code != 0 {
		t.Fatal(errOut)
	}
	taken := time.Date(2026, 12, 1, 9, 0, 0, 0, env.Zone)
	next := taken.Add(time.Hour)
	if err := extension.NoteReport(env.Layout, "ship", extension.ReportNote{TakenAt: &taken, NextAt: &next, Reason: "no route"}); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runDemo(env, "report", "--since", "3d")
	if want := "the report\n\nship gets it every 1h: last taken 2026-12-01 09:00, next at 2026-12-01 10:00; the last one was not taken: no route\n"; code != 0 || out != want || w.since[0] != "3d" {
		t.Fatalf("report: %d %v\n%q\nwant\n%q", code, w.since, out, want)
	}
	if code, out, _ := runDemo(env, "report", "--json"); code != 0 || strings.Contains(out, "ship") || !strings.Contains(out, `"kind"`) {
		t.Fatalf("report --json: %d %s", code, out)
	}
	if code, out, _ := runDemo(env, "report", "send", "ship", "--since", "7d"); code != 0 || out != "sent\n" || w.sent[0] != (extension.ReportSendArgs{Extension: "ship", Since: "7d"}) {
		t.Fatalf("send: %d %q %+v", code, out, w.sent)
	}
	w.tried = extension.ReportTried{Reason: "no route"}
	if code, _, errOut := runDemo(env, "report", "send", "ship"); code != api.ExitError || !strings.Contains(errOut, "ship did not take the report: no route") {
		t.Fatalf("send, not taken: %d %q", code, errOut)
	}
}

func TestAnUpdateThatBringsAReportShowsWhatGoesOutAndAsks(t *testing.T) {
	env, w := shipping(t)
	home := env.Layout.Home
	env.Environ = func() []string { return testGitEnv(home) }
	repo := home + "/repo"
	manifest := func(version, more string) map[string]string {
		return map[string]string{manifest.File: extdir.Head("chat", version, "b") + `, "commands": [
			{"name": "list", "kind": "query", "brief": "list", "run": ["sh"]}]` + more + `}`}
	}
	tagged(t, repo, "1.0.0", manifest("1.0.0", ""))
	if code, _, errOut := inMenu(env, enter, "extensions", "add", "file://"+repo); code != 0 || choiceOf(t, env, "chat") != nil {
		t.Fatalf("add: %d %q", code, errOut)
	}
	tagged(t, repo, "1.1.0", manifest("1.1.0", `, "report": {"every": "2h", "run": ["sh"]}`))
	code, out, errOut := inMenu(env, enter, "extensions", "update", "chat")
	c := choiceOf(t, env, "chat")
	if code != 0 || !strings.Contains(out, "Gets a report every 2h and sends it where it likes") || c == nil || !c.On || c.Every != 2*time.Hour ||
		c.From.IsZero() || strings.Join(w.changed, " ") != "chat" {
		t.Fatalf("update: %d %q %+v, told %v\n%s", code, errOut, c, w.changed, out)
	}
	// The next version asks nothing and keeps what was chosen.
	tagged(t, repo, "1.2.0", manifest("1.2.0", `, "report": {"every": "5m", "run": ["sh"]}`))
	if code, _, errOut := manage(env, nil, "extensions", "update", "chat"); code != 0 || *choiceOf(t, env, "chat") != *c {
		t.Fatalf("the next version: %d %q %+v", code, errOut, choiceOf(t, env, "chat"))
	}
}
