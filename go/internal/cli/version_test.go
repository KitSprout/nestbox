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
	"nestbox/internal/proc"
	sw "nestbox/internal/switching"
)

// updateClient answers update with the nestbox part's state.
type updateClient string

func (c updateClient) Call(api.Request) (api.Response, error) {
	if c == "" {
		return api.Response{}, &api.Error{Code: "warden_down", Exit: api.ExitWardenDown}
	}
	return api.Response{OK: true, Data: json.RawMessage(`{"parts":[{"module":"selfupdate","key":"nestbox","state":` + string(c) + `}]}`)}, nil
}

func versionDecls() []*decl.Decl {
	d := decl.New("app")
	d.Command(decl.Command{Name: "version", Brief: "show nestbox's version", Synopsis: "nestbox version [--json]",
		Kind: decl.CommandQuery, NoFields: true})
	return []*decl.Decl{d}
}

func TestVersionTellsOfASwitchToANewerVersionOnly(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, state, own, want string
	}{
		{"on trial", `{"switching_to":"0.2.3","switching_done_at":"2026-12-19T14:20:00Z"}`, "0.2.2", "nestbox 0.2.2 (0.2.3 switching, done about 14:20)\n"},
		{"waiting", `{"switching_to":"0.2.3","switching_done_at":""}`, "0.2.2", "nestbox 0.2.2 (0.2.3 switching, waiting for idle folders)\n"},
		{"none", `{"switching_to":"","switching_done_at":""}`, "0.2.2", "nestbox 0.2.2\n"},
		{"an older warden", `{"mode":"auto"}`, "0.2.2", "nestbox 0.2.2\n"},
		{"the new version itself", `{"switching_to":"0.2.3","switching_done_at":""}`, "0.2.3", "nestbox 0.2.3\n"},
		{"a newer one", `{"switching_to":"0.2.3","switching_done_at":""}`, "0.2.4", "nestbox 0.2.4\n"},
		{"no warden", "", "0.2.2", "nestbox 0.2.2\n"},
	} {
		var out, errb bytes.Buffer
		code := Run(console.Env{Decls: versionDecls(), Client: updateClient(c.state), Stdout: &out, Stderr: &errb, Zone: time.UTC,
			Version: c.own}, []string{"version"})
		if code != 0 || out.String() != c.want || errb.Len() != 0 {
			t.Errorf("%s: exit %d, %q, %q; want %q", c.name, code, out.String(), errb.String(), c.want)
		}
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
	if code := <-done; code != 0 || out.String() != "nestbox 0.2.2\n" {
		t.Fatalf("exit %d, %q", code, out.String())
	}
}

// versionOn runs version 0.4.1 on a host with the journal of a switch to 0.5.0
// as change leaves it; process 812 runs there.
func versionOn(t *testing.T, client console.Client, change func(*sw.Journal), args ...string) string {
	t.Helper()
	lay := layout.Layout{Data: t.TempDir()}
	writeJournal(t, lay, change)
	procs := coretest.NewFakeProc()
	procs.Add(proc.Info{PID: 812, UID: 1, Run: "a"})
	var out, errb bytes.Buffer
	if code := Run(console.Env{Decls: versionDecls(), Client: client, Stdout: &out, Stderr: &errb, Zone: time.UTC, Layout: lay, Proc: procs,
		Version: "0.4.1"}, append([]string{"version"}, args...)); code != 0 || errb.Len() != 0 {
		t.Errorf("exit %d, %q", code, errb.String())
	}
	return out.String()
}

func ended(outcome, code string) func(*sw.Journal) {
	return func(j *sw.Journal) { j.End(outcome, code, "why", time.Date(2027, 3, 2, 14, 11, 0, 0, time.UTC)) }
}

// A switch under way comes first, by its journal or else by the warden, and
// then the last one that failed. A nestbox of 0.4.0 reads the version from the first two
// words of each form.
func TestVersionTellsOfTheSwitchInItsJournal(t *testing.T) {
	t.Parallel()
	const (
		undriven = ", and nothing drives it: run 'nestbox install' to settle it"
		asked    = "nestbox 0.4.1 (0.4.2 switching, waiting for idle folders)"
	)
	driven := func(stage string) func(*sw.Journal) {
		return func(j *sw.Journal) { j.Stage, j.Driver = stage, &sw.Driver{PID: 812, Run: "a"} }
	}
	for name, c := range map[string]struct {
		journal func(*sw.Journal)
		want    string
		to      string // switching_to
	}{
		"it converts":            {driven(sw.StageConvert), "nestbox 0.4.1 (switching to 0.5.0: convert)", "0.5.0"},
		"it starts":              {driven(sw.StageStart), "nestbox 0.4.1 (switching to 0.5.0: start)", "0.5.0"},
		"handed on, not taken":   {func(j *sw.Journal) { j.Stage = sw.StageBackup }, "nestbox 0.4.1 (switching to 0.5.0: backup" + undriven + ")", "0.5.0"},
		"its driver is gone":     {func(j *sw.Journal) { j.Driver = &sw.Driver{PID: 813, Run: "a"} }, "nestbox 0.4.1 (switching to 0.5.0: convert" + undriven + ")", "0.5.0"},
		"at its check":           {driven(sw.StageCheck), asked, "0.4.2"},
		"it returned":            {ended(sw.OutcomeReturned, sw.CodeNoSpace), asked, "0.4.2"},
		"it was refused":         {ended(sw.OutcomeFailed, sw.CodeFileRefused), asked, "0.4.2"},
		"it returned, no code":   {ended(sw.OutcomeReturned, ""), asked, "0.4.2"},
		"it was cancelled":       {ended(sw.OutcomeFailed, sw.CodeCancelled), asked, "0.4.2"},
		"it is done":             {ended(sw.OutcomeDone, ""), asked, "0.4.2"},
		"from another version":   {func(j *sw.Journal) { j.From = "0.4.0"; ended(sw.OutcomeReturned, sw.CodeCutOff)(j) }, asked, "0.4.2"},
		"of Claude Code":         {func(j *sw.Journal) { j.Kind = sw.KindClaude }, asked, "0.4.2"},
		"of Claude Code, failed": {func(j *sw.Journal) { j.Kind = sw.KindClaude; ended(sw.OutcomeReturned, sw.CodeStartFailed)(j) }, asked, "0.4.2"},
		"of a later form":        {func(j *sw.Journal) { j.Schema = 9 }, asked, "0.4.2"},
	} {
		warden := updateClient(`{"switching_to":"0.4.2","switching_done_at":""}`)
		out := versionOn(t, warden, c.journal)
		if out != c.want+"\n" {
			t.Errorf("%s: %q, want %q", name, out, c.want)
		}
		if w := strings.Fields(out); len(w) < 2 || w[0] != "nestbox" || w[1] != "0.4.1" {
			t.Errorf("%s: 0.4.0 does not read the version from %q", name, out)
		}
		js := versionOn(t, warden, c.journal, "--json")
		var got VersionForm
		if err := json.Unmarshal([]byte(js), &got); err != nil || got.SwitchingTo != c.to || got.SwitchingDoneAt != "" || !strings.HasPrefix(js, `{"version":"0.4.1","test":false,`) {
			t.Errorf("%s, as JSON: %q (%v), want the switch to %q", name, js, err, c.to)
		}
	}
}

// Where the warden names no switch, or does not answer, the last one that failed
// is told.
func TestVersionTellsOfTheLastSwitchThatFailed(t *testing.T) {
	t.Parallel()
	for want, journal := range map[string]func(*sw.Journal){
		"convert, no_space":     ended(sw.OutcomeReturned, sw.CodeNoSpace),
		"convert, file_refused": ended(sw.OutcomeFailed, sw.CodeFileRefused),
		"convert":               ended(sw.OutcomeReturned, ""),
	} {
		for name, warden := range map[string]updateClient{"no switch": `{"switching_to":"","switching_done_at":""}`, "no warden": ""} {
			out := versionOn(t, warden, journal)
			if out != "nestbox 0.4.1 (the switch to 0.5.0 failed: "+want+")\n" {
				t.Errorf("%s, %s: %q", name, want, out)
			}
			if w := strings.Fields(out); len(w) < 2 || w[0] != "nestbox" || w[1] != "0.4.1" {
				t.Errorf("0.4.0 does not read the version from %q", out)
			}
			if js := versionOn(t, warden, journal, "--json"); !strings.Contains(js, `"switching_to":"","switching_done_at":""`) {
				t.Errorf("%s, as JSON: %q", name, js)
			}
		}
	}
}

// A last switch that did not fail, or that says nothing of this version, is
// not told, whether the warden answers or not.
func TestVersionIsSilentOfALastSwitchThatDidNotFail(t *testing.T) {
	t.Parallel()
	for name, journal := range map[string]func(*sw.Journal){
		"cancelled":              ended(sw.OutcomeFailed, sw.CodeCancelled),
		"done":                   ended(sw.OutcomeDone, ""),
		"from another version":   func(j *sw.Journal) { j.From = "0.4.0"; ended(sw.OutcomeReturned, sw.CodeCutOff)(j) },
		"of Claude Code":         func(j *sw.Journal) { j.Kind = sw.KindClaude },
		"of Claude Code, failed": func(j *sw.Journal) { j.Kind = sw.KindClaude; ended(sw.OutcomeReturned, sw.CodeStartFailed)(j) },
	} {
		for who, warden := range map[string]updateClient{"no switch": `{"switching_to":"","switching_done_at":""}`, "no warden": ""} {
			if out := versionOn(t, warden, journal); out != "nestbox 0.4.1\n" {
				t.Errorf("%s, %s: %q", name, who, out)
			}
		}
	}
}

// A warden that does not answer is not waited for where the journal has a
// switch that is under way.
func TestVersionAsksNoWardenWhereTheJournalSaysIt(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"--json"}} {
		if out := versionOn(t, askedClient{t}, nil, args...); !strings.Contains(out, "0.5.0") {
			t.Errorf("%v: %q", args, out)
		}
	}
}

// askedClient fails the test when it is asked.
type askedClient struct{ t *testing.T }

func (c askedClient) Call(r api.Request) (api.Response, error) {
	c.t.Errorf("the warden was asked for %s", r.Op)
	return api.Response{}, &api.Error{Code: "warden_down", Exit: api.ExitWardenDown}
}
