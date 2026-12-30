package extensions_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/ipc"
	"nestbox/internal/manifest"
)

// speaker is an extension of interface 2 whose service has a channel, with the settings
// server and token, a secret, and rest beside them in its manifest.
func (w *world) speaker(rec extform.Record, rest string) {
	w.t.Helper()
	dir := filepath.Join(w.Layout.Home, "pinger")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(`{"interface": 2, "name": "pinger", "version": "1.0.0", "brief": "b",
		"settings": [{"key": "server", "ask": "Server", "default": "one"}, {"key": "token", "ask": "Token", "secret": true, "optional": true}],
		"service": {"run": ["sh", "./run.sh"], "channel": "stdio", "window": 3}`+rest+`}`), 0o600); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("sleep 1000\n"), 0o700); err != nil {
		w.t.Fatal(err)
	}
	rec.Source, rec.ServiceAsked = extform.Source{Kind: extform.FromFolder, Address: dir}, true
	if err := coretest.SaveExtension(w.Layout, "pinger", rec); err != nil {
		w.t.Fatal(err)
	}
	w.changed()
}

// heard is what the program was given since the last call, as its lines.
func (w *world) heard() (out []map[string]any) {
	w.t.Helper()
	all := w.Keeper.Sent(ipc.TypeChannelIn)
	for _, m := range all[w.read:] {
		var line map[string]any
		if err := json.Unmarshal([]byte(m.Line), &line); err != nil || m.Service != service {
			w.t.Fatalf("not a line for it: %+v", m)
		}
		if line["protocol"] != 2.0 || strings.Contains(m.Line, "\n") {
			w.t.Errorf("no envelope of the contract: %s", m.Line)
		}
		out = append(out, line)
	}
	w.read = len(all)
	return out
}

// types are the types of lines, a notice by what it tells.
func types(lines []map[string]any) (out []string) {
	for _, l := range lines {
		s := l["type"].(string)
		if s == "notice" {
			s = l["what"].(string)
		}
		out = append(out, s)
	}
	return out
}

func (w *world) wrote(lines ...string) {
	w.Keeper.Wrote(service, lines...)
	w.Settle()
}

func says(kind, id, fields string) string {
	return fmt.Sprintf(`{"protocol":2,"type":%q,"id":%q%s}`, kind, id, fields)
}

// opens answers the hello that the program was given last.
func (w *world) opens() {
	w.t.Helper()
	lines := w.heard()
	if n := len(lines); n == 0 || lines[n-1]["type"] != "hello" {
		w.t.Fatalf("no hello came last: %v", types(lines))
	}
	w.wrote(says("hello", lines[len(lines)-1]["id"].(string), ""))
}

func TestAChannelOpensWithAHelloAndAnswersWhatItsProgramAsks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	if specs, _, _ := w.Keeper.State(); specs[service].Channel != ipc.ChannelStdio {
		t.Fatalf("the keeper is asked for no channel: %+v", specs[service])
	}
	lines := w.heard()
	if len(lines) != 1 || lines[0]["type"] != "hello" || lines[0]["window"] != 3.0 || lines[0]["nestbox"] == "" || lines[0]["host"].(map[string]any)["name"] == "" {
		t.Fatalf("the first lines: %v", lines)
	}
	cfg := lines[0]["config"].(map[string]any)
	if got, _ := json.Marshal(cfg["choices"]); string(got) != `{"service":{"on":true},"settings":{"server":"one","token":{"set":false}}}` || cfg["name"] != "pinger" {
		t.Errorf("the configuration: %s", got)
	}
	// Nothing else is exchanged before the program has answered.
	w.wrote(says("config", "c0", ""))
	if got := w.heard(); len(got) != 1 || got[0]["id"] != "c0" || got[0]["error"].(map[string]any)["code"] != "bad_arguments" {
		t.Errorf("before the hello was answered: %v", got)
	}
	w.wrote(says("hello", "another", ""))
	if got := w.heard(); len(got) != 1 || got[0]["error"].(map[string]any)["code"] != "bad_arguments" {
		t.Errorf("a hello that answers none: %v", got)
	}
	id := lines[0]["id"].(string)
	w.wrote(says("hello", id, ""), says("hello", id, ""), says("config", "c1", ""), says("poll", "p1", ""))
	got := w.heard()
	if len(got) != 2 || got[0]["id"] != "c1" || got[0]["error"] != nil || got[0]["name"] != "pinger" || got[1]["id"] != "p1" || got[1]["error"].(map[string]any)["code"] != "unknown_operation" {
		t.Errorf("answered: %v", got)
	}
}

func TestALineThatIsNoEnvelopeIsAnsweredAndLoggedAndTheChannelStaysOpen(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.opens()
	w.heard()
	w.wrote("starting ...", "", `{"protocol":2,"type":"config"`, `[1]`, `{"protocol":2,"type":"dance","id":"d1"}`, `{"protocol":2,"type":"notice","id":"n1","what":"stopping"}`)
	w.Keeper.Channel(service, w.Keeper.PIDOf(service), ipc.Message{Line: strings.Repeat("x", 1000), Cut: ipc.CutTooLong}, ipc.Message{Lost: 7})
	w.Settle()
	var got []string
	for _, l := range w.heard() {
		id, _ := l["id"].(string)
		got = append(got, id+" "+l["error"].(map[string]any)["code"].(string))
	}
	if want := []string{" bad_arguments", " bad_arguments", " bad_arguments", "d1 unknown_operation", "n1 bad_arguments", " bad_arguments"}; !slices.Equal(got, want) {
		t.Errorf("answered %q, want %q", got, want)
	}
	w.wrote(says("config", "c1", ""))
	if l := w.heard(); len(l) != 1 || l[0]["error"] != nil {
		t.Errorf("the channel is not open any more: %v", l)
	}
	w.Advance(time.Minute)
	log, _ := os.ReadFile(w.Layout.ServiceLog(service.Parts()))
	if !strings.Contains(string(log), "wrote on its channel what is no envelope:\n  starting ...\n  {\"protocol\":2,\"type\":\"config\"\n  [1]\n  xxx") || strings.Contains(string(log), "dance") {
		t.Errorf("the service's log:\n%s", log)
	}
	// The lines of the last run that ended are that run's own.
	w.Keeper.OutputOf(service, "", "bye\n")
	w.Keeper.ExitOf(service, 1)
	w.Settle()
	w.wrote("again")
	w.Advance(time.Minute)
	if got := w.lines(); !slices.Equal(got, []string{"bye"}) {
		t.Errorf("the last run printed %q", got)
	}
}

func TestAThousandRequestsAreAnsweredInTheirOrderAndEveryOneOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.opens()
	w.heard()
	var lines []string
	for i := range 1000 {
		lines = append(lines, says("config", fmt.Sprint(i), ""))
	}
	w.wrote(lines...)
	got := w.heard()
	for i, l := range got {
		if l["id"] != fmt.Sprint(i) || l["error"] != nil {
			t.Fatalf("answer %d is %v", i, l["id"])
		}
	}
	if len(got) != 1000 {
		t.Errorf("%d answers", len(got))
	}
}

func TestAProgramThatDoesNotAnswerTheHelloIsAProblemAndIsAskedAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	first := w.heard()[0]["id"].(string)
	w.Advance(29 * time.Second)
	if e := w.listed(); e.State != "ok" || len(w.heard()) != 0 {
		t.Fatalf("within its time: %s %s", e.State, e.Reason)
	}
	w.Advance(time.Second)
	if e := w.listed(); e.State != "problem" || e.Reason != "its background service does not answer on its channel" || e.Service.State != ipc.StateRunning {
		t.Fatalf("after its time: %s %s", e.State, e.Reason)
	}
	w.Advance(time.Minute)
	if got := w.heard(); len(got) != 1 || got[0]["type"] != "hello" || got[0]["id"] != first {
		t.Fatalf("asked again with %v", got)
	}
	w.Advance(30*time.Second + 5*time.Minute)
	if got := w.heard(); len(got) != 1 || w.listed().State != "problem" {
		t.Fatalf("and again with %v", got)
	}
	w.Advance(20 * time.Second)
	w.wrote(says("hello", first, "")) // late
	if e := w.listed(); e.State != "ok" {
		t.Errorf("once it answers: %s %s", e.State, e.Reason)
	}
	w.Advance(3 * time.Hour)
	if got := w.heard(); len(got) != 0 {
		t.Errorf("an open channel is told %v", types(got))
	}
}

func TestSavingASettingTellsAProgramWithAChannelAndRestartsNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.opens()
	w.heard()
	pid := w.Keeper.PIDOf(service)
	// The environment of the login shell changed meanwhile, too.
	w.plugin = "2.0.0"
	w.environ()
	w.speaker(extform.Record{Settings: map[string]string{"server": "two"}}, "")
	got := w.heard()
	if w.Keeper.PIDOf(service) != pid || !slices.Equal(types(got), []string{"config_changed"}) {
		t.Fatalf("it runs as %d, before as %d, told %v", w.Keeper.PIDOf(service), pid, types(got))
	}
	if s := got[0]["config"].(map[string]any)["choices"].(map[string]any)["settings"].(map[string]any); s["server"] != "two" {
		t.Errorf("told %v", s)
	}
	w.changed()
	if got := w.heard(); len(got) != 0 {
		t.Errorf("with nothing changed it is told %v", types(got))
	}
	// A warden that starts opens anew and restarts nothing either.
	w.Restart()
	w.Settle()
	if got := types(w.heard()); w.Keeper.PIDOf(service) != pid || !slices.Equal(got, []string{"hello"}) {
		t.Errorf("after a new warden it runs as %d, told %v", w.Keeper.PIDOf(service), got)
	}
	// Its next run begins with what was chosen.
	w.Keeper.ExitOf(service, 1)
	w.Settle()
	w.Keeper.Report(ipc.ServiceProc{Service: service, State: ipc.StateBackoff})
	w.Settle()
	if specs, _, _ := w.Keeper.State(); !slices.Contains(specs[service].Env, "NESTBOX_EXT_SET_SERVER=two") {
		t.Errorf("its next run gets %v", specs[service].Env)
	}
	// Another program is another run, which the one before is told of first.
	w.speaker(extform.Record{Settings: map[string]string{"server": "two"}}, "")
	w.opens()
	w.heard()
	pid = w.Keeper.PIDOf(service)
	file := filepath.Join(w.Layout.Home, "pinger", manifest.File)
	text, _ := os.ReadFile(file)
	if err := os.WriteFile(file, []byte(strings.Replace(string(text), `"./run.sh"`, `"./run.sh", "--loud"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	w.changed()
	if got := types(w.heard()); w.Keeper.PIDOf(service) == pid || !slices.Equal(got, []string{"stopping", "hello"}) {
		t.Errorf("with other arguments it runs as %d, before as %d, told %v", w.Keeper.PIDOf(service), pid, got)
	}
}

func TestAProgramIsToldBeforeItIsStopped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.opens()
	w.heard()
	w.rests("pinger")
	if got := types(w.heard()); !slices.Equal(got, []string{"stopping"}) || w.Keeper.PIDOf(service) != 0 {
		t.Errorf("told %v", got)
	}
	w.changed()
	w.opens()
	w.heard()
	w.speaker(extform.Record{ServiceOff: true}, "")
	if got := types(w.heard()); !slices.Equal(got, []string{"config_changed", "stopping"}) || w.Keeper.PIDOf(service) != 0 {
		t.Errorf("turned off it is told %v", got)
	}
}

// What a program wrote while no warden was there is answered, also before it has
// answered the new hello; what a run that has ended asked for is done and not answered.
func TestLinesOfBeforeAreAnsweredToTheRunThatWroteThem(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.opens()
	w.heard()
	old := w.Keeper.PIDOf(service)
	w.Restart()
	w.wrote(says("config", "c1", ""), says("hello", "of-the-warden-before", ""))
	got := w.heard()
	if !slices.Equal(types(got), []string{"hello", "answer"}) || got[1]["id"] != "c1" || got[1]["error"] != nil {
		t.Fatalf("after a new warden: %v", got)
	}
	w.wrote(says("hello", got[0]["id"].(string), ""))
	w.Keeper.ExitOf(service, 1)
	w.Settle()
	w.opens()
	w.heard()
	w.Keeper.Channel(service, old, ipc.Message{Line: says("config", "c2", "")}, ipc.Message{Line: says("health", "h", `,"state":"problem","message":"old"`)},
		ipc.Message{Line: "half a li", Cut: ipc.CutUnfinished})
	w.Settle()
	if got := w.heard(); len(got) != 0 || w.listed().State != "ok" {
		t.Errorf("a run is told what another asked: %v; %s", got, w.listed().Reason)
	}
}

func TestWhatAProgramSaysOfItselfCountsWhileItRuns(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, `, "page": {}, "commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}, {"name": "add", "kind": "action", "brief": "b", "run": ["sh"]}]`)
	w.opens()
	if e := w.listed(); e.Health != nil || e.Page == nil || e.Page.URL != "" {
		t.Fatalf("before it said anything: %+v, %+v", e.Health, e.Page)
	}
	w.wrote(says("health", "s1", `,"state":"problem","message":"signed out\nmore"`), says("page", "s2", `,"url":"http://127.0.0.1:8420/"`),
		says("page", "s3", `,"url":"file:///etc/passwd"`), says("page", "s4", `,"url":"http://u:p@127.0.0.1/"`))
	at := w.Clock.Now()
	if got := w.heard(); len(got) != 3 { // the message has two lines, and two are no addresses
		t.Errorf("refused: %v", got)
	}
	w.wrote(says("health", "s1", `,"state":"problem","message":"signed out"`))
	w.Advance(time.Minute)
	told := func(when string) {
		t.Helper()
		e := w.listed()
		if e.State != "problem" || e.Reason != "signed out" || e.Health == nil || !e.Health.At.Equal(at) || e.Page.URL != "http://127.0.0.1:8420/" {
			t.Errorf("%s: %s %q, %+v, %+v", when, e.State, e.Reason, e.Health, e.Page)
		}
	}
	told("said")
	for _, command := range []string{"list", "add"} { // it holds up none of its commands
		if _, e := w.run(coretest.Terminal(), true, extrun.RunArgs{Extension: "pinger", Command: command}); e != nil {
			t.Errorf("%s does not run: %+v", command, e)
		}
	}
	w.changed()
	told("after a change that leaves it running")
	w.Restart()
	w.Settle()
	told("after a new warden")
	w.Keeper.ExitOf(service, 1)
	w.Settle()
	if e := w.listed(); e.State != "ok" || e.Health != nil || e.Page.URL != "" {
		t.Errorf("the run after it: %s %q, %+v, %+v", e.State, e.Reason, e.Health, e.Page)
	}
}

// What stands in the lines, a secret's file among them, is in no log of nestbox's.
func TestNothingOfTheChannelGoesIntoTheLog(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{Settings: map[string]string{"server": "quite-private"}}, "")
	if err := os.MkdirAll(w.Layout.ExtensionSecrets("pinger"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Layout.ExtensionSecrets("pinger"), "token"), []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.opens()
	w.changed()
	lines := w.heard()
	if text, _ := json.Marshal(lines); !strings.Contains(string(text), `"token":{"set":true}`) || strings.Contains(string(text), "s3cret") {
		t.Errorf("it is told %s", text)
	}
	w.wrote("quite-private junk")
	if log := fmt.Sprintf("%+v", w.Logs.Records()); !strings.Contains(log, "extensions.channel") || strings.Contains(log, "quite-private") || strings.Contains(log, "s3cret") {
		t.Errorf("the log has it, or nothing of the channel")
	}
}

// A change of what is chosen says whether the service is started again; taken up anew, one
// with a channel is, since its code can be another.
func TestAChangeOfAServiceWithAChannelRestartsItOnlyWhereItsCodeIsTakenUpAnew(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{Allowed: map[string]extform.Allowed{}, Settings: map[string]string{}}, "")
	w.opens()
	w.heard()
	pid := w.Keeper.PIDOf(service)
	p, e := w.propose(extform.KindSet, `{"extension":"pinger","choices":{"settings":{"server":"two"}}}`)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.HasSuffix(p.Statement, "\nApplies at once.") {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	w.yes(p.ID)
	if got := types(w.heard()); w.Keeper.PIDOf(service) != pid || !slices.Equal(got, []string{"config_changed"}) {
		t.Errorf("set: it runs as %d, before as %d, told %v", w.Keeper.PIDOf(service), pid, got)
	}
	if _, e := w.propose(extform.KindSet, `{"extension":"pinger","choices":{"health":{"every":"10m"}}}`); e == nil || !strings.Contains(e.Message, "has no health check of its own") {
		t.Errorf("a check at an interval: %v", e)
	}
	p, e = w.propose(extform.KindUpdate, `{"extension":"pinger"}`)
	if e != nil {
		t.Fatal(e)
	}
	w.yes(p.ID)
	if s := w.state(p.ID); s.State != "applied" {
		t.Fatalf("%+v", s)
	}
	if got := types(w.heard()); w.Keeper.PIDOf(service) == pid || !slices.Equal(got, []string{"stopping", "hello"}) {
		t.Errorf("taken up anew: it runs as %d, before as %d, told %v", w.Keeper.PIDOf(service), pid, got)
	}
}

// A program that does not read its channel holds nobody up: what it was to be given is said
// to be left, and the channel counts as not answered.
func TestAProgramThatDoesNotReadIsNotAnswering(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeChannelIn: {Code: ipc.CodeChannelFull, Error: "full"}}
	w.speaker(extform.Record{}, "")
	w.Advance(time.Minute)
	if e := w.listed(); e.State != "problem" || !strings.Contains(e.Reason, "does not answer on its channel") {
		t.Errorf("%s %s", e.State, e.Reason)
	}
	w.Keeper.Refusals = nil
	w.heard()
	w.Advance(time.Minute)
	w.opens()
	if e := w.listed(); e.State != "ok" {
		t.Errorf("once it reads: %s %s", e.State, e.Reason)
	}
}

// One that goes on with the spec of before a change stays stopped while an update has it so.
func TestAServiceThatWasToldOfAChangeIsNotStartedWhileAnUpdateHasItStopped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.opens()
	w.speaker(extform.Record{Settings: map[string]string{"server": "two"}}, "")
	if !w.rests("pinger") {
		t.Fatal("it was not stopped")
	}
	w.c.Services().InvalidateSpecs()
	w.Advance(time.Minute)
	if pid := w.Keeper.PIDOf(service); pid != 0 {
		t.Fatalf("it runs as %d", pid)
	}
	w.changed()
	if specs, _, _ := w.Keeper.State(); w.Keeper.PIDOf(service) == 0 || !slices.Contains(specs[service].Env, "NESTBOX_EXT_SET_SERVER=two") {
		t.Errorf("after the update it runs as %d with %v", w.Keeper.PIDOf(service), specs[service].Env)
	}
}

func TestAProgramIsToldOfASecretThatWasGivenAnew(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{Allowed: map[string]extform.Allowed{}, Settings: map[string]string{}}, "")
	w.opens()
	w.heard()
	for i, value := range []string{"first", "second"} {
		p, e := w.atTerminal(extform.KindSet, extform.SetContent{Extension: "pinger", Secrets: []string{"token"}})
		if e != nil {
			t.Fatal(e)
		}
		if r := w.Call(coretest.Terminal(), true, extform.OpSecrets, extform.SecretsArgs{ID: p.ID, Values: map[string]string{"token": value}}); !r.OK {
			t.Fatal(r.Error)
		}
		w.yes(p.ID)
		got := w.heard()
		if text, _ := json.Marshal(got); !slices.Equal(types(got), []string{"config_changed"}) || strings.Contains(string(text), value) {
			t.Errorf("secret %d: told %s", i+1, text)
		}
	}
}

// Another run can have the process number of the one before, as after a restart of the computer.
func TestWhatARunSaidIsNotTakenForTheWordOfOneWithTheSameNumber(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.opens()
	w.wrote(says("health", "h", `,"state":"problem","message":"signed out"`))
	w.Advance(time.Minute)
	pid := w.Keeper.PIDOf(service)
	if w.listed().Reason != "signed out" {
		t.Fatal("not said")
	}
	code := 0
	w.Keeper.Report(ipc.ServiceProc{Service: service, State: ipc.StateExited, ExitCode: &code, Restarts: 1})
	w.Settle()
	w.Advance(time.Second)
	w.Keeper.Report(ipc.ServiceProc{Service: service, State: ipc.StateRunning, PID: pid, Restarts: 1, Start: w.Clock.Now()})
	w.Settle()
	if e := w.listed(); e.Health != nil || e.State != "ok" {
		t.Errorf("the next run: %s %q", e.State, e.Reason)
	}
}

func TestTheHelloThatAMistakeInTheManifestKeptBackComesOnceItIsRepaired(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	file := filepath.Join(w.Layout.Home, "pinger", manifest.File)
	whole, _ := os.ReadFile(file)
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Restart()
	w.Settle()
	w.heard()
	w.Advance(30 * time.Minute)
	if got := w.heard(); len(got) != 0 {
		t.Fatalf("told %v", types(got))
	}
	if err := os.WriteFile(file, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	w.listed()
	if got := types(w.heard()); !slices.Equal(got, []string{"hello"}) {
		t.Errorf("repaired, it is told %v", got)
	}
}

// What is refused is told once in the log, and a configuration that did not arrive comes
// with the next change; one that changed before the hello was answered comes after it.
func TestAConfigurationThatDidNotArriveIsToldLater(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.speaker(extform.Record{Settings: map[string]string{"server": "two"}}, "")
	if got := types(w.heard()); !slices.Equal(got, []string{"hello"}) {
		t.Fatalf("before the hello was answered: %v", got)
	}
	hello := w.Keeper.Sent(ipc.TypeChannelIn)[0]
	var h struct{ ID string }
	_ = json.Unmarshal([]byte(hello.Line), &h)
	w.wrote(says("hello", h.ID, ""))
	if got := types(w.heard()); !slices.Equal(got, []string{"config_changed"}) {
		t.Fatalf("after it: %v", got)
	}
	w.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeChannelIn: {Code: ipc.CodeChannelFull, Error: "full"}}
	w.speaker(extform.Record{Settings: map[string]string{"server": "three"}}, "")
	for range 100 {
		w.wrote("junk")
	}
	if n := len(w.Logs.Find("extensions", "extensions.channel", "line_refused", "")); n != 1 {
		t.Errorf("%d warnings", n)
	}
	w.Keeper.Refusals = nil
	w.heard()
	w.changed()
	if got := types(w.heard()); !slices.Equal(got, []string{"config_changed"}) {
		t.Errorf("once it reads: %v", got)
	}
	w.Advance(time.Minute)
	log, _ := os.ReadFile(w.Layout.ServiceLog(service.Parts()))
	if n := strings.Count(string(log), "junk"); n != 50 || !strings.Contains(string(log), "more of it than is kept here") {
		t.Errorf("%d stray lines are kept", n)
	}
}

// taken is how many lines the keeper was told are dealt with, and in how many words.
func (w *world) taken() (lines, words int) {
	for _, m := range w.Keeper.Sent(ipc.TypeChannelTaken) {
		lines, words = lines+m.Lines, words+1
	}
	return lines, words
}

// The keeper sends no more lines than it is told are dealt with. A program that prints
// without a pause gets that word at a pace, its lines are counted and not each answered,
// and its state says so until it pauses.
func TestAProgramThatWritesWithoutAPauseIsHeldBackAndSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.opens()
	w.heard()
	half := make([]string, ipc.ExtChannelWindow/2)
	for i := range half {
		half[i] = "connection closed"
	}
	before, _ := w.taken()
	const loud = "problem its background service writes on its channel without a pause and is held back"
	state := func() string { l := w.listed(); return strings.TrimSpace(l.State + " " + l.Reason) }
	prints := func(times int) { // as many as the keeper sends: what is taken in 100 ms
		for range times {
			w.Keeper.Channel(service, w.Keeper.PIDOf(service), ipc.Message{Line: "connection closed", Held: true})
			w.Keeper.Wrote(service, half...)
			w.Keeper.Wrote(service, half...)
			w.Advance(100 * time.Millisecond)
		}
	}
	goesOn := func(d time.Duration) { // for as long the keeper says now and then that it held it back
		for ; d > 0; d -= time.Second {
			w.Keeper.Channel(service, w.Keeper.PIDOf(service), ipc.Message{Line: "connection closed", Held: true})
			w.Advance(time.Second)
		}
	}
	const rounds = 8
	for i := range rounds {
		prints(1)
		if _, words := w.taken(); words > i+2 {
			t.Fatalf("%d words after %d ms", words, (i+1)*100)
		}
	}
	if n, _ := w.taken(); n-before < 2*(rounds-1)*len(half) || n-before > 2*rounds*len(half)+rounds+1 { // the answer to the hello is a line too
		t.Errorf("%d lines are said to be dealt with", n-before)
	}
	if got := w.heard(); len(got) != 50 {
		t.Errorf("%d answers", len(got))
	}
	if got := state(); got != "ok" {
		t.Errorf("after a second: %s", got)
	}
	goesOn(8 * time.Second)
	if got := state(); got != "ok" {
		t.Errorf("after nine seconds: %s", got)
	}
	goesOn(3 * time.Second)
	if got := state(); got != loud {
		t.Errorf("after twelve seconds: %s", got)
	}
	if n := len(w.Logs.Find("extensions", "extensions.channel", "no_pause", "")); n != 1 {
		t.Errorf("%d warnings", n)
	}
	w.Advance(11 * time.Second)
	if got := state(); got != "ok" {
		t.Errorf("once it paused: %s", got)
	}
	// What a busy one writes is taken as it comes, in bursts too: the keeper held nothing back.
	for range 11 {
		for range 3 {
			w.Keeper.Wrote(service, half...)
		}
		w.Advance(time.Second)
	}
	if got := state(); got != "ok" {
		t.Errorf("1,500 lines at once each second: %s", got)
	}
	// Nor does a new run have the name of the one before.
	goesOn(12 * time.Second)
	if got := state(); got != loud {
		t.Errorf("again: %s", got)
	}
	w.Keeper.ExitOf(service, 1)
	w.Settle()
	w.Advance(time.Second)
	if got := state(); got == loud {
		t.Errorf("a new run: %s", got)
	}
}

// A request is dealt with once it is answered, so no more of them wait than may come.
func TestARequestIsDealtWithOnceItIsAnswered(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.speaker(extform.Record{}, "")
	w.opens()
	w.heard()
	total := 1 // the answer to the hello
	var lines []string
	for i := range ipc.ExtChannelWindow {
		lines = append(lines, says("config", fmt.Sprintf("c%d", i), ""))
	}
	w.Keeper.Wrote(service, lines...)
	w.Settle()
	w.Advance(time.Second)
	total += len(lines)
	n, _ := w.taken()
	if len(w.heard()) != len(lines) || n > total || n <= total-ipc.ExtChannelWindow/2 {
		t.Errorf("%d of %d are said to be dealt with", n, total)
	}
	// What is left is said once it is the half of what may be on its way, to the last one.
	for ; total < n+ipc.ExtChannelWindow/2; total++ {
		w.Keeper.Wrote(service, "one more")
	}
	w.Settle()
	w.Advance(time.Second)
	if n, _ := w.taken(); n != total {
		t.Errorf("%d of %d are said to be dealt with in the end", n, total)
	}
}
