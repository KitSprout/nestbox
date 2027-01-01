package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// versionClient answers version_show with these members beside the version.
type versionClient string

func (c versionClient) Call(api.Request) (api.Response, error) {
	if c == "" {
		return api.Response{}, &api.Error{Code: "warden_down", Exit: api.ExitWardenDown}
	}
	return api.Response{OK: true, Data: json.RawMessage(c)}, nil
}

func versionDecls() []*decl.Decl {
	d := decl.New("app")
	d.Command(decl.Command{Name: "version", Brief: "show the versions", Synopsis: "nestbox version [--check] [--json]",
		Kind: decl.CommandQuery, JSON: api.VersionForm{}, Schema: 2, Verbose: []string{"claude_code.missing"}, Flags: []decl.Flag{{Name: "check", Doc: "look first"}}},
		decl.Command{Name: "folders", Kind: decl.CommandInternal})
	return []*decl.Decl{d}
}

const noAnswer = "nestbox did not answer, so no more is known.\n"

// standing is an answer of the warden's of 0.2.2, with change made to it.
func standing(change func(*api.VersionForm)) versionClient {
	v := api.VersionForm{Version: "0.2.2",
		Nestbox: &api.NestboxVersions{Version: "0.2.2", UpdatedBy: "nestbox", FoldersOnOtherVersion: []api.OtherVersion{},
			KindVersions: api.KindVersions{Outcome: api.OutcomeUpToDate, Mode: "auto", LastCheckAt: "2026-12-19T14:00:00Z"}},
		ClaudeCode: &api.ClaudeVersions{Version: "2.1.350", State: "ok", Channel: "latest", Missing: []api.Missing{},
			KindVersions: api.KindVersions{Outcome: api.OutcomeUpToDate, Mode: "auto", LastCheckAt: "2026-12-19T14:00:00Z"}}}
	change(&v)
	b, _ := json.Marshal(v)
	return versionClient(b)
}

func TestVersionShowsHowTheVersionsStand(t *testing.T) {
	t.Parallel()
	const claude = "Claude Code 2.1.350, channel latest\n  up to date; last check 2026-12-19 14:00\n"
	const checked = "; last check 2026-12-19 14:00\n"
	for name, c := range map[string]struct {
		client versionClient
		own    string
		want   string
	}{
		"up to date":                      {standing(func(*api.VersionForm) {}), "0.2.2", "nestbox 0.2.2\n  up to date" + checked + claude},
		"updates are off for one of them": {standing(func(v *api.VersionForm) { v.Nestbox.Mode = "off" }), "0.2.2", "nestbox 0.2.2\n  up to date; updates off" + checked + claude},
		"updates are off for both": {standing(func(v *api.VersionForm) {
			v.Nestbox.Mode, v.Nestbox.Outcome, v.Nestbox.Available, v.ClaudeCode.Mode = "off", api.OutcomeNewVersion, "0.2.3", "off"
		}), "0.2.2", "nestbox 0.2.2\n  new version 0.2.3; updates off" + checked + "Claude Code 2.1.350, channel latest\n  up to date; updates off" + checked},
		"updates are off, and none was looked for": {standing(func(v *api.VersionForm) {
			v.Nestbox.Mode, v.Nestbox.Outcome, v.ClaudeCode.Mode, v.ClaudeCode.Outcome, v.ClaudeCode.Reason = "off", api.OutcomeNotChecked, "off", api.OutcomeNotChecked, api.ReasonNoKey
		}), "0.2.2", "nestbox 0.2.2\n  not checked; updates off" + checked + "Claude Code 2.1.350, channel latest\n  not checked: this build has no release key" + checked},
		"on trial, with updates off": {standing(func(v *api.VersionForm) {
			v.Nestbox.Mode, v.Nestbox.Outcome, v.Nestbox.Switch = "off", api.OutcomeSwitching, &api.SwitchUnderWay{To: "0.2.3", Stage: "keeper"}
		}), "0.2.2", "nestbox 0.2.2 (switching to 0.2.3: restarting nestbox on it)\n  switching to 0.2.3: restarting nestbox on it" + checked + claude},
		"on trial": {standing(func(v *api.VersionForm) {
			v.Nestbox.Outcome, v.Nestbox.Switch = api.OutcomeSwitching, &api.SwitchUnderWay{To: "0.2.3", Stage: "keeper", EndsAt: "2026-12-19T14:20:00Z"}
		}), "0.2.2", "nestbox 0.2.2 (switching to 0.2.3: restarting nestbox on it, done about 14:20)\n  switching to 0.2.3: restarting nestbox on it, done about 14:20" + checked + claude},
		"waiting for folders": {standing(func(v *api.VersionForm) {
			v.Nestbox.Outcome, v.Nestbox.Switch = api.OutcomeSwitching, &api.SwitchUnderWay{To: "0.2.3", Stage: "keeper", WaitingFor: "idle", Folders: []string{"web", "docs"}}
		}), "0.2.2", "nestbox 0.2.2 (switching to 0.2.3: restarting nestbox on it, waiting for idle folders: web, docs)\n  switching to 0.2.3: restarting nestbox on it, waiting for idle folders: web, docs" + checked + claude},
		"waiting for a job": {standing(func(v *api.VersionForm) {
			v.Nestbox.Outcome, v.Nestbox.Switch = api.OutcomeSwitching, &api.SwitchUnderWay{To: "0.2.3", Stage: "check", WaitingFor: "login_renewal"}
		}), "0.2.2", "nestbox 0.2.2 (switching to 0.2.3: checking this host, waiting for the login renewal to end)\n  switching to 0.2.3: checking this host, waiting for the login renewal to end" + checked + claude},
		"others still run, and one is held": {standing(func(v *api.VersionForm) {
			v.Nestbox.FoldersOnOtherVersion = []api.OtherVersion{{Folder: "entry", Version: "0.2.1"}, {Folder: "web", Version: "0.2.0", Hold: "login_invalid"}}
		}), "0.2.2", "nestbox 0.2.2\n  up to date" + checked + "  The service of entry still runs 0.2.1.\n  The service of web still runs 0.2.0, since it cannot restart: login invalid.\n" + claude},
		"what is in use is refused": {standing(func(v *api.VersionForm) {
			v.Nestbox.Outcome, v.Nestbox.Reason = api.OutcomeRefused, "bad_signature"
			v.ClaudeCode.Outcome, v.ClaudeCode.Reason = api.OutcomeRefused, api.ReasonBelowMinimum
		}), "0.2.2", "nestbox 0.2.2\n  0.2.2 refused: its signature is wrong" + checked +
			"Claude Code 2.1.350, channel latest\n  2.1.350 refused: below the minimum version in Claude Code's settings" + checked},
		"the last switches, and failing checks": {standing(func(v *api.VersionForm) {
			v.Nestbox.CheckFailedSince, v.Nestbox.Outcome, v.Nestbox.Reason = "2026-12-18T09:00:00Z", api.OutcomeCheckFailed, api.ReasonNoSpace
			v.Nestbox.LastSwitch = &api.LastSwitch{From: "0.2.1", To: "0.2.2", At: "2026-12-10T08:00:00Z", Outcome: "done", AskedBy: &api.SwitchedBy{Type: "session", Session: "studio/web/2"}, Notes: []string{"A time is gone."}}
			v.ClaudeCode.LastSwitch = &api.LastSwitch{From: "2.1.350", To: "2.1.351", At: "2026-12-11T08:00:00Z", Outcome: "returned", Code: "no_hook_signal"}
			v.ClaudeCode.Outcome, v.ClaudeCode.Reason, v.ClaudeCode.Available = api.OutcomeHeld, "no_hook_signal", "2.1.351"
			v.ClaudeCode.Missing = []api.Missing{{Capability: "login_end", What: "the end of the login", Instead: "no reminder comes"}}
		}), "0.2.2", "nestbox 0.2.2\n  last check failed: the disk is full; last check 2026-12-19 14:00; no check has succeeded since 2026-12-18 09:00\n" +
			"  last update: 0.2.1 to 0.2.2, 2026-12-10 08:00, asked for in studio/web/2\n    A time is gone.\n" +
			"Claude Code 2.1.350, channel latest\n  2.1.351 held: its sessions do not run nestbox's plugin" + checked +
			"  last update: 2.1.350 to 2.1.351, 2026-12-11 08:00, by itself; it failed (no hook signal), and 2.1.350 runs again\n  It lacks the end of the login, so no reminder comes.\n"},
		"the command is not of the version that runs": {standing(func(*api.VersionForm) {}), "0.2.4",
			"nestbox 0.2.4\n  This command is of 0.2.4; nestbox 0.2.2 runs.\n  up to date" + checked + claude},
		"a warden of before": {`{"parts":[]}`, "0.2.2", "nestbox 0.2.2\n" + noAnswer},
		"no warden":          {"", "0.2.2", "nestbox 0.2.2\n" + noAnswer},
	} {
		var out, errb bytes.Buffer
		code := Run(console.Env{Decls: versionDecls(), Client: c.client, Stdout: &out, Stderr: &errb, Zone: time.UTC, Version: c.own}, []string{"version"})
		if code != 0 || out.String() != c.want || errb.Len() != 0 {
			t.Errorf("%s: exit %d, %q\n%s\nwant\n%s", name, code, errb.String(), out.String(), c.want)
		}
	}
}

// A nestbox that would switch to this one runs its version --json first and reads version
// and words by their names; so did 0.4.1, whose reader this is.
func TestVersionInJSONKeepsWhatAnEarlierVersionReads(t *testing.T) {
	t.Parallel()
	for name, client := range map[string]versionClient{"without a warden": "", "with one": standing(func(*api.VersionForm) {})} {
		var out, errb bytes.Buffer
		if code := Run(console.Env{Decls: versionDecls(), Client: client, Stdout: &out, Stderr: &errb, Version: "0.2.3"}, []string{"version", "--json"}); code != 0 {
			t.Fatalf("%s: exit %d, %s", name, code, errb.String())
		}
		var says struct {
			Version string   `json:"version"`
			Words   []string `json:"words"`
		}
		if err := json.Unmarshal(out.Bytes(), &says); err != nil || says.Version != "0.2.3" || len(says.Words) == 0 {
			t.Errorf("%s: %+v, %v\n%s", name, says, err, out.String())
		}
		var all map[string]json.RawMessage
		_ = json.Unmarshal(out.Bytes(), &all)
		for _, field := range []string{"schema", "host", "version", "test", "words", "nestbox", "claude_code", "not_read"} {
			if _, ok := all[field]; !ok {
				t.Errorf("%s: no %s in %s", name, field, out.String())
			}
		}
		if len(all) != 8 || client == "" && (string(all["nestbox"]) != "null" || !strings.Contains(string(all["not_read"]), "nestbox") || !strings.Contains(string(all["not_read"]), "claude_code")) {
			t.Errorf("%s: %s", name, out.String())
		}
	}
	var out bytes.Buffer
	if code := Run(console.Env{Decls: versionDecls(), Client: versionClient(""), Stdout: &out, Stderr: &bytes.Buffer{}, Version: "0.2.3"},
		strings.Fields("version --json --fields version,test")); code != 0 || !strings.Contains(out.String(), `"version":"0.2.3"`) || !strings.Contains(out.String(), `"test":false`) || strings.Contains(out.String(), "words") {
		t.Errorf("exit %d: %s", code, out.String())
	}
}

func TestVersionCheckNeedsNestboxToRun(t *testing.T) {
	t.Parallel()
	var out, errb bytes.Buffer
	if code := Run(console.Env{Decls: versionDecls(), Client: versionClient(""), Stdout: &out, Stderr: &errb, Version: "0.2.3"}, []string{"version", "--check"}); code != api.ExitWardenDown || out.Len() != 0 {
		t.Errorf("exit %d, %q, %q", code, out.String(), errb.String())
	}
}

// silentClient never answers.
type silentClient struct{}

func (silentClient) Call(api.Request) (api.Response, error) { select {} }

func TestVersionDoesNotWaitForAWardenThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	clk := clocktest.New(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	var out bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(console.Env{Decls: versionDecls(), Client: silentClient{}, Stdout: &out, Stderr: &bytes.Buffer{}, Clock: clk,
			Version: "0.2.2"}, []string{"version"})
	}()
	clk.BlockUntil(1)
	clk.Advance(versionAskTimeout)
	if code := <-done; code != 0 || out.String() != "nestbox 0.2.2\n"+noAnswer {
		t.Fatalf("exit %d, %q", code, out.String())
	}
}

// lateClient answers once the command has begun to print, after it stopped
// waiting.
type lateClient struct{ release, answered chan struct{} }

func (c lateClient) Call(api.Request) (api.Response, error) {
	<-c.release
	defer close(c.answered)
	return api.Response{OK: true, Host: "late"}, nil
}

type releasing struct {
	bytes.Buffer
	c lateClient
}

func (w *releasing) Write(p []byte) (int, error) {
	close(w.c.release)
	<-w.c.answered
	return w.Buffer.Write(p)
}

// The race detector fails this test when the late answer writes where the
// command reads.
func TestAnAnswerAfterVersionStoppedWaitingChangesNothing(t *testing.T) {
	t.Parallel()
	clk := clocktest.New(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	out := &releasing{c: lateClient{make(chan struct{}), make(chan struct{})}}
	done := make(chan int, 1)
	go func() {
		done <- Run(console.Env{Decls: versionDecls(), Client: out.c, Stdout: out, Stderr: &bytes.Buffer{}, Clock: clk, Version: "0.2.2"},
			[]string{"version", "--json", "--fields", "version"})
	}()
	clk.BlockUntil(1)
	clk.Advance(versionAskTimeout)
	if code := <-done; code != 0 || !strings.Contains(out.String(), `"version":"0.2.2"`) {
		t.Fatalf("exit %d, %q", code, out.String())
	}
}

// A switch that converted the data has just ended, and the warden, which answers only once
// it has noted what became of the permission rules, does not yet: the command waits for it,
// a few seconds.
func TestVersionWaitsForTheNotesOfAConversionThatHasJustEnded(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		kind, outcome string
		ago           time.Duration
		from          int // the question that is answered first
		notes         bool
	}{
		"just now":                 {switchlog.KindConversion, switchlog.OutcomeDone, time.Second, 4, true},
		"it failed and stays":      {switchlog.KindConversion, switchlog.OutcomeFailed, time.Second, 4, true},
		"the warden stays away":    {switchlog.KindConversion, switchlog.OutcomeDone, time.Second, 1000, false},
		"a while ago":              {switchlog.KindConversion, switchlog.OutcomeDone, time.Minute, 4, false},
		"the data went back":       {switchlog.KindConversion, switchlog.OutcomeReturned, time.Second, 4, false},
		"nothing was converted":    {switchlog.KindRolling, switchlog.OutcomeDone, time.Second, 4, false},
		"the clock was moved back": {switchlog.KindConversion, switchlog.OutcomeDone, -time.Hour, 4, false},
	} {
		lay := layout.Layout{Data: t.TempDir()}
		j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerInstall, Kind: c.kind, From: "0.4.1", To: "0.5.0"}
		j.Begin(switchlog.StageStart, start)
		j.End(c.outcome, "", "", start)
		clk, stop := clocktest.PumpedOf(1)
		began := clk.Now()
		j.Result.At = switchlog.At(began.Add(-c.ago))
		coretest.PlantJournal(t, lay, j)
		asked := 0
		_, answered := afterConversion(&console.Run{Env: console.Env{Layout: lay, Clock: clk}}, func() (api.VersionForm, bool) {
			asked++
			return api.VersionForm{}, asked >= c.from
		})
		took := clk.Now().Sub(began)
		stop()
		if answered != c.notes || took > 2*notesWait || (asked > 0) != (c.notes || c.from == 1000) {
			t.Errorf("%s: answered %v after %s and %d questions", name, answered, took, asked)
		}
		if !c.notes {
			continue
		}
		asked = 0
		var out bytes.Buffer
		client := clientFunc(func(api.Request) (api.Response, error) {
			if asked++; asked == 1 {
				return api.Response{}, api.ErrNoWarden
			}
			return standing(func(v *api.VersionForm) {
				v.Nestbox.LastSwitch = &api.LastSwitch{From: "0.4.1", To: "0.5.0", Outcome: c.outcome, Notes: []string{"A rule was added."}}
			}).Call(api.Request{})
		})
		code := Run(console.Env{Decls: versionDecls(), Client: client, Stdout: &out, Stderr: &bytes.Buffer{}, Clock: clocktest.New(began), Layout: lay, Zone: time.UTC, Version: "0.5.0"}, []string{"version"})
		if code != 0 || !strings.Contains(out.String(), "    A rule was added.\n") {
			t.Errorf("%s: exit %d\n%s", name, code, out.String())
		}
	}
}
