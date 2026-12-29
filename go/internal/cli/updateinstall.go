package cli

import (
	"cmp"
	"errors"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/switchlog"
)

// Beside a database that a later version wrote, the warden manages nothing and may not run
// at all. The command then has the newest release installed itself, by the steps of
// install, and answers as any update does.

// cannotUpdate says whether the answer of the warden, or that there was none, is one that
// data of a later version can be the cause of.
func cannotUpdate(resp api.Response, err error) bool {
	e := resp.Error
	if err != nil && !errors.As(err, &e) {
		return false
	}
	return e != nil && (e.Code == api.CodeNewerData || e.Code == console.CodeWardenDown)
}

// byInstall installs the newest release in place of the warden; false where the data is
// none of a later version or a switch is under way, and where another than the user at a
// terminal asks: the warden cannot say then whether it may.
func (f *updateFollower) byInstall() (code int, done bool) {
	r := f.r
	if r.Env.Setup == nil || !r.Env.Terminal || r.Env.FromClaude != nil && r.Env.FromClaude() {
		return 0, false
	}
	if j := f.journal(); j.UnderWay() && j.Stands() && j.ToSettle() == "" {
		return 0, false
	}
	var in console.InstallForm
	code, _, err := r.Env.Setup("install", console.SetupOptions{Update: true, JSON: r.JSON, Install: &in})
	if in.Outcome == "" && err == nil {
		return 0, false
	}
	if err != nil {
		r.Errf("%v", err)
		in.Message = cmp.Or(in.Message, err.Error())
	}
	f.result.Message, f.result.Outcome = in.Message, installedAs(in, code)
	f.result.From, f.p.To = text(in.From), in.Version
	f.result.Stage, f.result.Code, f.result.Detail = text(in.Stage), text(in.Code), text(in.Detail)
	for _, x := range in.Extensions {
		f.p.Extensions = append(f.p.Extensions, switchlog.Extension{Name: x.Name, Version: x.Version, Problems: []string{x.Reason}})
	}
	if j := f.journal(); j != nil && j.ID != f.before && j.To == in.Version && j.Result != nil {
		if form := j.EndedForm(r.Env.Layout); form != nil && j.Result.Outcome == switchlog.OutcomeDone {
			f.result.Notes = form.Notes
			for _, n := range form.Notes {
				r.Say("%s", n)
			}
		} else if j.Result.Outcome == switchlog.OutcomeReturned {
			f.result.Outcome = switchlog.OutcomeReturned
		}
		if j.Claude != nil && j.Result.Outcome == switchlog.OutcomeDone {
			f.result.ClaudeCode = api.ClaudeResult{From: j.Claude.From, To: j.Claude.To, Outcome: switchlog.OutcomeDone}
		}
	}
	if f.p.To == f.result.From {
		f.p.To = ""
	}
	if code != api.ExitOK {
		code = api.ExitError
	}
	return f.answer(code), true
}

// installedAs is the outcome of an update that an install did.
func installedAs(in console.InstallForm, code int) string {
	switch {
	case code == api.ExitWardenDown: // the version is in place, and nothing answers
		return updateUnknown
	case in.Outcome != "installed" && in.Outcome != "already_installed":
		return switchlog.OutcomeFailed
	case in.Stage != nil: // it was handed on
		return updateStarted
	}
	return switchlog.OutcomeDone
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}
