package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/switchlog"
)

// refuses is a warden that answers every request with code.
type refuses struct {
	*warden
	code string
}

func (u *refuses) Call(api.Request) (api.Response, error) {
	e := &api.Error{Code: u.code, Exit: api.ExitError, Message: "It manages nothing.", Where: "The ways out."}
	if u.code == console.CodeWardenDown {
		return api.Response{}, &api.Error{Code: u.code, Exit: api.ExitWardenDown, Message: "The nestbox warden is not running."}
	}
	return api.Response{V: 1, Error: e}, nil
}

func given(s string) *string { return &s }

// Where the warden manages nothing over data of a later version, or does not run, the
// command has the newest release installed and gives the answer of an update.
func TestAnUpdateBesideAWardenThatManagesNothingIsAnInstall(t *testing.T) {
	t.Parallel()
	updated := console.InstallForm{Outcome: "installed", Message: "nestbox is updated from 0.4.1 to 0.5.0.", Version: "0.5.0", From: given("0.4.1"),
		Extensions: []console.InstallExtension{{Name: "notes", Version: "1.2.0", Reason: "p"}}}
	none := console.InstallForm{Outcome: "failed", Message: "There is no newer nestbox.", Version: "0.4.1", From: given("0.4.1"), Stage: given("check"),
		Code: given("data_too_new"), Detail: given("why")}
	handed := updated
	handed.Stage = given("start")
	for name, c := range map[string]struct {
		code    string
		form    console.InstallForm
		exit    int
		answers int // the exit code of install, where it is another
		err     error
		session bool
		piped   bool   // no terminal
		runs    bool   // another switch is under way
		end     string // the outcome of the switch by its journal
		asks    bool
		says    string // on standard error
		want    api.UpdateResult
	}{
		"updated": {code: api.CodeNewerData, form: updated, asks: true, end: switchlog.OutcomeDone, want: api.UpdateResult{Outcome: "done", From: "0.4.1", To: "0.5.0",
			Message: updated.Message, ClaudeCode: api.ClaudeResult{From: "2.1.330", To: "2.1.360", Outcome: "done"}, Extensions: []api.ResultExtension{{Name: "notes", Version: "1.2.0", Reason: "p"}}}},
		"no warden runs": {code: console.CodeWardenDown, form: updated, asks: true, want: api.UpdateResult{Outcome: "done", From: "0.4.1", To: "0.5.0", Message: updated.Message,
			Extensions: []api.ResultExtension{{Name: "notes", Version: "1.2.0", Reason: "p"}}}},
		"it goes on alone": {code: api.CodeNewerData, form: handed, asks: true, want: api.UpdateResult{Outcome: "started", From: "0.4.1", To: "0.5.0", Message: updated.Message, Stage: "start",
			Extensions: []api.ResultExtension{{Name: "notes", Version: "1.2.0", Reason: "p"}}}},
		"it went back": {code: api.CodeNewerData, form: console.InstallForm{Outcome: "failed", Message: "It failed.", Version: "0.5.0", From: given("0.4.1"), Stage: given("convert"), Code: given("convert_failed")},
			exit: api.ExitError, err: errors.New("It failed."), asks: true, end: switchlog.OutcomeReturned, says: "It failed.",
			want: api.UpdateResult{Outcome: "returned", From: "0.4.1", To: "0.5.0", Message: "It failed.", Stage: "convert", Code: "convert_failed"}},
		"none is newer": {code: api.CodeNewerData, form: none, exit: api.ExitError, err: errors.New("There is no newer nestbox."), asks: true, says: "There is no newer nestbox.",
			want: api.UpdateResult{Outcome: "failed", From: "0.4.1", Message: none.Message, Stage: "check", Code: "data_too_new", Detail: "why"}},
		"the data is read":    {code: console.CodeWardenDown, exit: api.ExitWardenDown, asks: true, says: "The nestbox warden is not running."},
		"another refusal":     {code: "not_allowed", form: updated, exit: api.ExitError, says: "It manages nothing."},
		"a session's command": {code: api.CodeNewerData, form: updated, session: true, exit: api.ExitError, says: "It manages nothing."},
		"no terminal":         {code: api.CodeNewerData, form: updated, piped: true, exit: api.ExitError, says: "It manages nothing."},
		"a switch under way":  {code: console.CodeWardenDown, form: updated, runs: true, exit: api.ExitWardenDown, says: "nestbox is updating to 0.5.0 (keeper)"},
		"it could not begin": {code: console.CodeWardenDown, exit: api.ExitError, err: errors.New("No home folder."), asks: true, says: "No home folder.",
			want: api.UpdateResult{Outcome: "failed", Message: "No home folder."}},
		"in place without an answer": {code: api.CodeNewerData, form: console.InstallForm{Outcome: "failed", Message: "It is in place but does not run.", Version: "0.5.0", From: given("0.4.1"), Stage: given("start"), Code: given("start_failed")},
			answers: api.ExitWardenDown, exit: api.ExitError, err: errors.New("It is in place but does not run."), asks: true, says: "It is in place but does not run.",
			want: api.UpdateResult{Outcome: "unknown", From: "0.4.1", To: "0.5.0", Message: "It is in place but does not run.", Stage: "start", Code: "start_failed"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWarden(t)
			for _, args := range [][]string{{"update"}, {"update", "--json"}} {
				before := switchAt(switchlog.KindRolling, switchlog.StageKeeper)
				if before.ID = "sw-1"; !c.runs {
					before = withEnd(before, switchlog.OutcomeDone, "", "")
					before.To, before.Claude = "0.5.0", &switchlog.Claude{From: "1.0.0", To: "1.0.1"} // which is not told as this one
				}
				if err := switchlog.Write(w.h.Layout.SwitchJournal(), before); err != nil {
					t.Fatal(err)
				}
				asked := 0
				var out, errOut safeBuffer
				env := console.Env{Decls: w.h.W.Declarations(), Client: &refuses{w, c.code}, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, Terminal: !c.piped,
					Zone: time.UTC, Clock: clock.Real(), Layout: w.h.Layout, FromClaude: func() bool { return c.session },
					Signals: func() (<-chan os.Signal, func()) { return nil, func() {} },
					Setup: func(name string, o console.SetupOptions) (int, string, error) {
						if asked++; name != "install" || !o.Update || o.JSON != (len(args) == 2) || o.Install == nil {
							t.Errorf("asked was %s with %+v", name, o)
						}
						*o.Install = c.form
						if c.end != "" {
							j := switchAt(switchlog.KindRolling)
							j.Claude = &switchlog.Claude{From: "2.1.330", To: "2.1.360"}
							if err := switchlog.Write(w.h.Layout.SwitchJournal(), withEnd(j, c.end, "", "")); err != nil {
								t.Error(err)
							}
						}
						return cmp.Or(c.answers, c.exit), "", c.err
					}}
				if code := Run(env, args); code != c.exit || (asked == 1) != c.asks || !strings.Contains(strings.ToLower(errOut.String()+out.String()), strings.ToLower(strings.TrimSuffix(c.says, "."))) {
					t.Errorf("%q: exit %d, asked %d times, it says %s", args, code, asked, errOut.String())
				}
				if len(args) == 1 || c.want.Outcome == "" {
					continue
				}
				var got api.UpdateResult
				if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
					t.Fatalf("%v: %s", err, out.String())
				}
				ext := slices.Equal(got.Extensions, c.want.Extensions)
				got.Extensions, got.Notes, c.want.Extensions = nil, nil, nil
				a, _ := json.Marshal(got)
				b, _ := json.Marshal(c.want)
				if !ext || string(a) != string(b) {
					t.Errorf("the answer is\n%s\nwant\n%s", a, b)
				}
			}
		})
	}
}
