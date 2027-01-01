package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

var switchedAt = time.Date(2027, 3, 2, 14, 10, 7, 0, time.UTC)

// driver is a process that runs: this one.
func driver() *switchlog.Driver { d := switchlog.Self(proc.System()); return &d }

// hostSwitching is a data location whose journal has a switch from 0.4.1 to
// 0.5.0 at stage; end, when not nil, ends it.
func hostSwitching(t *testing.T, stage string, end func(*switchlog.Journal)) layout.Layout {
	t.Helper()
	lay := coretest.TempLayout(t)
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0", Driver: driver()}
	j.Begin(stage, switchedAt)
	if end != nil {
		end(j)
	}
	coretest.PlantJournal(t, lay, j)
	return lay
}

// downClient finds no warden; err, when set, is what it finds instead.
type downClient struct{ err error }

func (c downClient) Call(api.Request) (api.Response, error) { return c.answer() }

func (c downClient) answer() (api.Response, error) {
	if c.err != nil {
		return api.Response{}, c.err
	}
	return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "nestbox's background process is not running."}
}

func runOn(t *testing.T, lay layout.Layout, c console.Client, args ...string) result {
	t.Helper()
	d := coreLikeDecls()
	d[0].Command(decl.Command{Name: "extensions remove", Kind: decl.CommandAction, Synopsis: "nestbox extensions remove <name>"},
		decl.Command{Name: "autostart off", Kind: decl.CommandInstall, Synopsis: "nestbox autostart off"},
		decl.Command{Name: "extensions check", Kind: decl.CommandQuery, Synopsis: "nestbox extensions check <folder>"})
	var out, errb bytes.Buffer
	code := Run(console.Env{Decls: d, Client: c, Stdout: &out, Stderr: &errb, Layout: lay, Terminal: true, Zone: time.UTC}, args)
	return result{code, out.String(), errb.String()}
}

func TestACommandThatFindsNoWardenSaysThatNestboxIsUpdating(t *testing.T) {
	t.Parallel()
	const says = "error: nestbox is updating to 0.5.0 (backup)\n"
	during := hostSwitching(t, switchlog.StageBackup, nil)
	if res := runOn(t, during, downClient{}, "changes"); res.code != api.ExitWardenDown || res.err != says {
		t.Errorf("%+v", res)
	}
	if res := runOn(t, during, downClient{}, "changes", "--json"); res.code != api.ExitWardenDown || !strings.Contains(res.out+res.err, `"code": "warden_down"`) ||
		!strings.Contains(res.out+res.err, "nestbox is updating to 0.5.0 (backup)") {
		t.Errorf("--json: %+v", res)
	}
	for name, res := range map[string]result{
		"after it": runOn(t, hostSwitching(t, switchlog.StageStart, func(j *switchlog.Journal) {
			j.End(switchlog.OutcomeReturned, switchlog.CodeStartFailed, "", switchedAt)
		}), downClient{}, "changes"),
		"no switch at all":  runOn(t, coretest.TempLayout(t), downClient{}, "changes"),
		"another user's":    runOn(t, during, downClient{&api.Error{Code: console.CodeOtherUser, Exit: api.ExitNotAllowed, Message: "No."}}, "changes"),
		"an unclear answer": runOn(t, during, downClient{errors.New("cut")}, "changes"),
	} {
		if strings.Contains(res.err, "updating") {
			t.Errorf("%s: %+v", name, res)
		}
	}
}

// Nor is anything stored while it cannot be told whether a switch is under way.
func TestNoCommandStoresAnythingWhileTheJournalCannotBeRead(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	coretest.PlantUnreadableJournal(t, lay)
	const why = "the journal of the last switch of versions cannot be read for now: open "
	const says = "error: nothing is changed: " + why
	if res := runOn(t, lay, downClient{}, "autostart", "off"); res.code != api.ExitWardenDown || !strings.HasPrefix(res.err, says) {
		t.Errorf("%+v", res)
	}
	if res := runOn(t, lay, downClient{}, "extensions", "remove", "notes"); res.code == 0 || !strings.HasPrefix(res.err, says) {
		t.Errorf("%+v", res)
	}
	// Whoever finds no warden is told the reason.
	if res := runOn(t, lay, downClient{}, "changes"); res.code != api.ExitWardenDown || !strings.HasPrefix(res.err, "error: "+why) {
		t.Errorf("%+v", res)
	}
	var out bytes.Buffer
	Run(console.Env{Decls: versionDecls(), Client: downClient{}, Stdout: &out, Stderr: &bytes.Buffer{}, Zone: time.UTC, Layout: lay, Version: "0.5.0"}, []string{"version"})
	if !strings.HasPrefix(out.String(), "nestbox 0.5.0\n") || !strings.Contains(out.String(), "could not be read: "+why) {
		t.Errorf("version: %q", out.String())
	}
}

// The records of the extensions are saved and converted too: what a command
// wrote into them meanwhile would be lost when the data goes back.
func TestNoCommandChangesAnExtensionWhileTheDataIsConverted(t *testing.T) {
	t.Parallel()
	if res := runOn(t, hostSwitching(t, switchlog.StageConvert, nil), downClient{}, "extensions", "remove", "notes"); res.code != api.ExitWardenDown ||
		res.err != "error: nestbox is updating to 0.5.0 (convert)\n" {
		t.Errorf("%+v", res)
	}
	if res := runOn(t, coretest.TempLayout(t), downClient{}, "extensions", "remove", "notes"); strings.Contains(res.err, "updating") {
		t.Errorf("%+v", res)
	}
	if res := runOn(t, hostSwitching(t, switchlog.StageConvert, nil), downClient{}, "extensions", "check", t.TempDir()); strings.Contains(res.err, "updating") {
		t.Errorf("one that changes nothing: %+v", res)
	}
}

func TestVersionShowsASwitchAndHowTheLastOneEndedWithoutAWarden(t *testing.T) {
	t.Parallel()
	ended := func(outcome, code string) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) { j.End(outcome, code, "", switchedAt) }
	}
	for name, c := range map[string]struct {
		stage string
		end   func(*switchlog.Journal)
		own   string
		want  string
	}{
		"under way":              {switchlog.StageConvert, nil, "0.4.1", "nestbox 0.4.1 (switching to 0.5.0: changing the stored data)\n"},
		"under way, the new one": {switchlog.StageStart, nil, "0.5.0", "nestbox 0.5.0 (switching to 0.5.0: starting it)\n"},
		"its driver is gone": {switchlog.StageConvert, func(j *switchlog.Journal) { j.Driver = &switchlog.Driver{PID: os.Getpid(), Run: "another start"} }, "0.4.1",
			"nestbox 0.4.1 (switching to 0.5.0: changing the stored data, and nothing drives it: run 'nestbox install' to settle it)\n"},
		"nobody has taken it": {switchlog.StageBackup, func(j *switchlog.Journal) { j.Driver = nil }, "0.4.1",
			"nestbox 0.4.1 (switching to 0.5.0: copying the stored data, and nothing drives it: run 'nestbox install' to settle it)\n"},
		"with an end that nothing brings": {switchlog.StageStart, func(j *switchlog.Journal) {
			at := switchlog.At(switchedAt)
			j.Trial, j.Driver = &switchlog.Trial{EndsAt: &at}, nil
		}, "0.4.1", "nestbox 0.4.1 (switching to 0.5.0: starting it, and nothing drives it: run 'nestbox install' to settle it)\n"},
		"with an end": {switchlog.StageStart, func(j *switchlog.Journal) {
			at := switchlog.At(switchedAt)
			j.Trial = &switchlog.Trial{EndsAt: &at}
		}, "0.4.1", "nestbox 0.4.1 (switching to 0.5.0: starting it, done about 14:10)\n"},
		"being checked":             {switchlog.StageCheck, nil, "0.4.1", "nestbox 0.4.1 (switching to 0.5.0: checking this host)\n"},
		"left while it was checked": {switchlog.StageCheck, func(j *switchlog.Journal) { j.Driver = &switchlog.Driver{} }, "0.4.1", "nestbox 0.4.1\n"},
		"it returned":               {switchlog.StageStart, ended(switchlog.OutcomeReturned, switchlog.CodeStartFailed), "0.4.1", "nestbox 0.4.1 (the update to 0.5.0 failed while starting it: start failed)\n"},
		"it stayed and failed":      {switchlog.StageStart, ended(switchlog.OutcomeFailed, switchlog.CodeStartFailed), "0.5.0", "nestbox 0.5.0 (the update to 0.5.0 failed while starting it: start failed)\n"},
		"it succeeded":              {switchlog.StageDone, ended(switchlog.OutcomeDone, ""), "0.5.0", "nestbox 0.5.0\n"},
		"it returned, updated now":  {switchlog.StageStart, ended(switchlog.OutcomeReturned, switchlog.CodeStartFailed), "0.5.0", "nestbox 0.5.0\n"},
		"ended by the user":         {switchlog.StageCheck, ended(switchlog.OutcomeFailed, switchlog.CodeCancelled), "0.4.1", "nestbox 0.4.1\n"},
	} {
		lay := hostSwitching(t, c.stage, c.end)
		var out, errb bytes.Buffer
		code := Run(console.Env{Decls: versionDecls(), Client: downClient{}, Stdout: &out, Stderr: &errb, Zone: time.UTC, Layout: lay, Version: c.own}, []string{"version"})
		if code != 0 || firstLine(out.String()) != c.want || errb.Len() != 0 {
			t.Errorf("%s: exit %d, %q, %q; want %q", name, code, out.String(), errb.String(), c.want)
		}
	}
	var out bytes.Buffer
	Run(console.Env{Decls: versionDecls(), Client: downClient{}, Stdout: &out, Stderr: &bytes.Buffer{}, Version: "0.4.1",
		Layout: hostSwitching(t, switchlog.StageConvert, nil)}, []string{"version", "--json"})
	var got api.VersionForm
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Version != "0.4.1" || got.Nestbox == nil || got.Nestbox.Switch == nil || got.Nestbox.Switch.To != "0.5.0" ||
		got.Nestbox.Switch.Stage != switchlog.StageConvert || got.ClaudeCode != nil || !strings.Contains(out.String(), `"claude_code"`) {
		t.Errorf("--json: %s, %v", out.String(), err)
	}
}

// Without a warden the record gives the switch alone: what else the object of nestbox holds
// is named as not read, and nothing of it says that there is none.
func TestVersionWithoutAWardenNamesWhatIsNotRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		end  func(*switchlog.Journal)
		last bool // the last switch is known
	}{"under way": {nil, false}, "ended": {func(j *switchlog.Journal) { j.End(switchlog.OutcomeDone, "", "", switchedAt) }, true}} {
		js := versionOn(t, downClient{}, hostSwitching(t, switchlog.StageConvert, c.end), "--json")
		var got struct {
			Nestbox map[string]json.RawMessage `json:"nestbox"`
			NotRead []string                   `json:"not_read"`
		}
		if err := json.Unmarshal([]byte(js), &got); err != nil {
			t.Fatal(err)
		}
		var unread []string
		_ = json.Unmarshal(got.Nestbox["not_read"], &unread)
		for field, v := range got.Nestbox {
			known := field == "not_read" || field == "switch" || field == "last_switch" && c.last
			if slices.Contains(unread, field) == known || !known && string(v) != "null" {
				t.Errorf("%s: %s is %s; not read: %q", name, field, v, unread)
			}
		}
		if !slices.Equal(got.NotRead, []string{"claude_code"}) || len(got.Nestbox) < 12 {
			t.Errorf("%s: %s", name, js)
		}
	}
}

// versionOn runs version 0.4.1 on the host lay, whose warden answers what client
// does.
func versionOn(t *testing.T, client console.Client, lay layout.Layout, args ...string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if code := Run(console.Env{Decls: versionDecls(), Client: client, Stdout: &out, Stderr: &errb, Zone: time.UTC, Layout: lay, Version: "0.4.1"},
		append([]string{"version"}, args...)); code != 0 || errb.Len() != 0 {
		t.Errorf("exit %d, %q", code, errb.String())
	}
	return out.String()
}

// A switch under way comes first, by its journal or else by the warden, and
// then the last one that failed, where that still says something of the version
// that runs. What reads the version from the line goes by its first two words.
func TestVersionTellsOfASwitchByItsJournalThenByTheWarden(t *testing.T) {
	t.Parallel()
	ended := func(outcome, code string) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) { j.End(outcome, code, "why", switchedAt) }
	}
	ofClaude := func(j *switchlog.Journal) { j.Kind = switchlog.KindClaude }
	const (
		none   = "nestbox 0.4.1"
		asked  = "nestbox 0.4.1 (switching to 0.4.2: restarting nestbox on it, waiting for idle folders)"
		failed = "nestbox 0.4.1 (the update to 0.5.0 failed while converting the stored data"
	)
	for name, c := range map[string]struct {
		journal func(*switchlog.Journal)
		alone   string // where the warden names no switch, or does not answer
		beside  string // where it names one
	}{
		"it converts":          {nil, "nestbox 0.4.1 (switching to 0.5.0: changing the stored data)", ""},
		"it returned":          {ended(switchlog.OutcomeReturned, switchlog.CodeNoSpace), failed + ": no space)", asked},
		"it was refused":       {ended(switchlog.OutcomeFailed, switchlog.CodeFileRefused), failed + ": file refused)", asked},
		"it returned, no code": {ended(switchlog.OutcomeReturned, ""), failed + ")", asked},
		"it was cancelled":     {ended(switchlog.OutcomeFailed, switchlog.CodeCancelled), none, asked},
		"it is done":           {ended(switchlog.OutcomeDone, ""), none, asked},
		"from another version": {func(j *switchlog.Journal) {
			j.From = "0.4.0"
			ended(switchlog.OutcomeReturned, switchlog.CodeCutOff)(j)
		}, none, asked},
		"of Claude Code": {ofClaude, none, asked},
		"of Claude Code, failed": {func(j *switchlog.Journal) {
			ofClaude(j)
			ended(switchlog.OutcomeReturned, switchlog.CodeStartFailed)(j)
		}, none, asked},
		"of a later form": {func(j *switchlog.Journal) { j.Schema = 9 }, none, asked},
	} {
		lay := hostSwitching(t, switchlog.StageConvert, c.journal)
		if c.beside == "" {
			c.beside = c.alone
		}
		names := func(v *api.VersionForm) {
			v.Nestbox.Switch = &api.SwitchUnderWay{To: "0.4.2", Stage: "keeper", WaitingFor: "idle"}
		}
		for who, w := range map[string]struct {
			warden versionClient
			want   string
		}{
			"no warden":          {"", c.alone},
			"it names no switch": {standing(func(*api.VersionForm) {}), c.alone},
			"it names one":       {standing(names), c.beside},
		} {
			out := versionOn(t, w.warden, lay)
			if firstLine(out) != w.want+"\n" {
				t.Errorf("%s, %s: %q, want %q", name, who, out, w.want)
			}
			if f := strings.Fields(out); len(f) < 2 || f[0] != "nestbox" || f[1] != "0.4.1" {
				t.Errorf("%s, %s: the version is not read from %q", name, who, out)
			}
			to := map[string]string{asked: "0.4.2", "nestbox 0.4.1 (switching to 0.5.0: changing the stored data)": "0.5.0"}[w.want]
			var got api.VersionForm
			names := ""
			js := versionOn(t, w.warden, lay, "--json")
			err := json.Unmarshal([]byte(js), &got)
			if got.Nestbox != nil && got.Nestbox.Switch != nil {
				names = got.Nestbox.Switch.To
			}
			if err != nil || names != to || got.Version != "0.4.1" {
				t.Errorf("%s, %s, as JSON: %s, want the switch to %q", name, who, js, to)
			}
		}
	}
}

func TestVersionTellsWhatAConversionCouldNotKeep(t *testing.T) {
	t.Parallel()
	const kept = "config/rules.toml could not be read and stays as it is."
	version := func(own string, end func(*switchlog.Journal)) string {
		lay := hostSwitching(t, switchlog.StageStart, end)
		for id, text := range map[string]string{"sw-0": "Of an earlier switch.", "sw-1": kept} {
			if err := switchlog.WriteRecord(lay, clocktest.New(switchedAt), id, "0.5.0", []switchlog.Line{{What: "events", Entries: 3},
				{What: "config/rules.toml", Text: text, Tell: true}, {What: "events", Entry: "7", Text: "Not for the user."}}); err != nil {
				t.Fatal(err)
			}
		}
		var out bytes.Buffer
		Run(console.Env{Decls: versionDecls(), Client: downClient{}, Stdout: &out, Stderr: &bytes.Buffer{}, Zone: time.UTC, Layout: lay, Version: own}, []string{"version"})
		return out.String()
	}
	done := func(j *switchlog.Journal) { j.End(switchlog.OutcomeDone, "", "", switchedAt) }
	if got := version("0.5.0", done); !strings.HasPrefix(got, "nestbox 0.5.0\n  last update: 0.4.1 to 0.5.0, 2027-03-02 14:10") || !strings.Contains(got, "\n    "+kept+"\n") || strings.Contains(got, "Not for") || strings.Contains(got, "earlier") {
		t.Errorf("%q", got)
	}
	if got := version("0.5.1", done); !strings.HasPrefix(got, "nestbox 0.5.1\n") || !strings.Contains(got, kept) { // until the next switch, whoever asks
		t.Errorf("a later version: %q", got)
	}
	if got := version("0.4.1", func(j *switchlog.Journal) {
		j.End(switchlog.OutcomeReturned, switchlog.CodeStartFailed, "", switchedAt)
	}); strings.Contains(got, kept) {
		t.Errorf("the data went back: %q", got)
	}
}

// waitingClient answers with each of its answers in turn, the last one again and
// again.
type waitingClient struct {
	answers []func() (api.Response, error)
	asked   int
}

func (c *waitingClient) Call(api.Request) (api.Response, error) {
	a := c.answers[min(c.asked, len(c.answers)-1)]
	c.asked++
	return a()
}

func TestACommandWaitsForTheJobThatStandsBeforeItAndSaysForWhat(t *testing.T) {
	t.Parallel()
	waits := func() (api.Response, error) { return api.Response{OK: true, WaitingFor: "switch"}, nil }
	c := &waitingClient{answers: []func() (api.Response, error){waits, waits, downClient{}.answer,
		func() (api.Response, error) {
			return api.Response{OK: true, Data: json.RawMessage(`{"changes":[]}`)}, nil
		}}}
	clk := clocktest.New(switchedAt)
	var out, errb bytes.Buffer
	lay, done := hostSwitching(t, switchlog.StageKeeper, nil), make(chan int, 1)
	go func() {
		done <- Run(console.Env{Decls: coreLikeDecls(), Client: c, Clock: clk, Stdout: &out, Stderr: &errb, Terminal: true, Zone: time.UTC,
			Layout: lay}, []string{"changes"})
	}()
	for range 3 {
		clk.BlockUntil(1)
		clk.Advance(api.AskAgain)
	}
	code := <-done
	if code != 0 || c.asked != 4 || strings.Count(errb.String(), "Waiting for the update on trial to end.\n") != 1 {
		t.Errorf("exit %d after %d requests, said %q", code, c.asked, errb.String())
	}
}

func TestASwitchLeftBehindInItsCheckIsNoneUnderWay(t *testing.T) {
	t.Parallel()
	for _, by := range []*switchlog.Driver{{}, nil} {
		lay := hostSwitching(t, switchlog.StageCheck, func(j *switchlog.Journal) { j.Driver = by })
		if res := runOn(t, lay, downClient{}, "changes"); !strings.Contains(res.err, "background process is not running") {
			t.Errorf("driven by %+v: %+v", by, res)
		}
	}
	checking := hostSwitching(t, switchlog.StageCheck, nil)
	if res := runOn(t, checking, downClient{}, "changes"); !strings.Contains(res.err, "nestbox is updating to 0.5.0 (check)") {
		t.Errorf("one that is being checked: %+v", res)
	}
}

func TestNoCommandChangesAnExtensionWhileTheDataGoesBackToACopy(t *testing.T) {
	t.Parallel()
	lay := hostSwitching(t, switchlog.StageConvert, func(j *switchlog.Journal) { j.Kind = switchlog.KindRestore })
	if res := runOn(t, lay, downClient{}, "extensions", "remove", "notes"); res.code != api.ExitWardenDown || !strings.Contains(res.err, "updating") {
		t.Errorf("%+v", res)
	}
}

func TestNestboxClaudeOpensWhileNestboxIsUpdating(t *testing.T) {
	t.Parallel()
	exe := executable(t)
	d := decl.New("app")
	d.Command(decl.Command{Name: "claude", Brief: "open Claude Code here", Synopsis: "nestbox claude [<argument>...]", Kind: decl.CommandAction, PassArgs: true})
	d.ServiceKind(decl.ServiceKind{Name: ipc.KindEntry, Doc: "The entry's.", Online: true})
	var errb bytes.Buffer
	opened := ""
	Run(console.Env{Decls: []*decl.Decl{d}, Client: downClient{}, Clock: clocktest.New(switchedAt), Stdout: &bytes.Buffer{}, Stderr: &errb,
		Layout: hostSwitching(t, switchlog.StageConvert, nil), Getwd: func() (string, error) { return "/srv/web", nil },
		Environ: func() []string { return nil },
		Exec:    func(exe string, _, _ []string) error { opened = exe; return errors.New("not in a test") },
		Offline: func() (console.Offline, error) {
			return console.Offline{Specs: []ipc.LaunchSpec{{Service: ipc.Folder("entry"), Cwd: "/srv/web", Exe: exe}}}, nil
		}}, []string{"claude"})
	if opened != exe || !strings.Contains(errb.String(), "warning: nestbox is updating to 0.5.0 (convert); Claude Code opens without it\n") {
		t.Errorf("opened %q, said %q", opened, errb.String())
	}
}

// The update begins while the command asks its question: the answer comes too
// late.
func TestAnExtensionIsNotAddedOrRemovedOnceTheUpdateHasBegun(t *testing.T) {
	env := demo(t, nil)
	begin := func(string) string {
		j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0", Driver: driver()}
		j.Begin(switchlog.StageBackup, switchedAt)
		coretest.PlantJournal(t, env.Layout, j)
		return "y\n"
	}
	for _, c := range []struct {
		args   []string
		code   int
		errOut string
		out    string
	}{
		// Each is a change, which waits.
		{[]string{"extensions", "add", "./demo", "--as", "two"}, 0, "", " is not applied yet: nestbox is updating to 0.5.0 (backup). nestbox tries again; run 'nestbox changes show chg-"},
		{[]string{"extensions", "remove", "demo"}, 0, "", " is not applied yet: nestbox is updating to 0.5.0 (backup). nestbox tries again; run 'nestbox changes show chg-"},
	} {
		args := c.args
		var out, errb safeBuffer
		env.Terminal, env.Stdin, env.Stdout, env.Stderr = true, &typist{out: &out, err: &errb, lines: []func(string) string{begin}}, &out, &errb
		if code := Run(env, args); code != c.code || errb.String() != c.errOut || !strings.Contains(out.String(), c.out) {
			t.Errorf("%q: exit %d, %q\n%s", args, code, errb.String(), out.String())
		}
		if err := os.Remove(env.Layout.SwitchJournal()); err != nil {
			t.Fatal(err)
		}
	}
	if got := coretest.ExtensionNames(env.Layout); !slices.Equal(got, []string{"demo"}) {
		t.Errorf("installed: %q", got)
	}
}

// The process that drove the switch is gone, or none took it: a later keeper or
// install goes on with it, and the command says which can be run. One that
// drives it is left alone, and a switch that changed nothing yet waits for no
// one.
func TestACommandSaysWhatToDoWhereNothingDrivesTheSwitch(t *testing.T) {
	t.Parallel()
	const settle = "(convert), and nothing drives it: run 'nestbox install' to settle it\n"
	for name, c := range map[string]struct {
		stage string
		by    *switchlog.Driver
		want  string
	}{
		"it is driven":        {switchlog.StageConvert, driver(), "(convert)\n"},
		"its driver is gone":  {switchlog.StageConvert, &switchlog.Driver{PID: os.Getpid(), Run: "another start"}, settle},
		"nobody has taken it": {switchlog.StageConvert, nil, settle},
		"it is only checked":  {switchlog.StageCheck, driver(), "(check)\n"},
	} {
		lay := hostSwitching(t, c.stage, func(j *switchlog.Journal) { j.Driver = c.by })
		if res := runOn(t, lay, downClient{}, "changes"); res.code != api.ExitWardenDown || res.err != "error: nestbox is updating to 0.5.0 "+c.want {
			t.Errorf("%s: %+v", name, res)
		}
	}
}

func firstLine(out string) string {
	line, _, _ := strings.Cut(out, "\n")
	return line + "\n"
}
