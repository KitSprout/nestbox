package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"nestbox/internal/ccsettings"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/extension"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// VersionForm is the answer of nestbox version --json. The release's check
// reads its first two members in this order.
type VersionForm struct {
	Version string `json:"version" doc:"the version of the nestbox command"`
	Test    bool   `json:"test" doc:"whether it is a build for tests"`
	// Words let a nestbox that would switch to this one check them against
	// the installed extensions' names first.
	Words []string `json:"words" doc:"the first words of its own commands, the earlier ones included"`
	api.SwitchForm
	Schema int `json:"schema" doc:"the version of this answer's form"`
}

// runVersion prints this program's version, or with --json the version and
// whether this is the tests' own build, with the switch that is under way, by
// its journal or else by the warden; the line also tells of the last one that
// failed. The line begins with the program's name and its version, by which the
// release's check reads it.
func runVersion(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	sw, running := switching(r)
	path := r.Env.Layout.SwitchJournal()
	underWay := switchlog.Current(path)
	last, unread := switchlog.Read(path)
	if underWay != nil { // what it says counts, with a warden or without one
		sw.SwitchingTo, sw.SwitchingDoneAt = underWay.To, ""
		if t := underWay.Trial; t != nil && t.EndsAt != nil {
			sw.SwitchingDoneAt = t.EndsAt.Format(time.RFC3339)
		}
	}
	if r.JSON {
		v := VersionForm{Version: r.Env.Version, Test: r.Env.TestBuild, Words: r.OwnWords, SwitchForm: sw, Schema: console.Schema}
		if r.Pick.Named() {
			data, _ := json.Marshal(v)
			return r.Answer(c, data)
		}
		return r.EmitJSON(v) // its members in their order, which the release's check reads
	}
	line := "nestbox " + r.Env.Version
	switch {
	case underWay != nil:
		line += " (switching to " + underWay.To + ": " + underWay.Stage
		if settle := underWay.ToSettle(); settle != "" {
			line += settle // nothing brings its end
		} else if t := underWay.Trial; t != nil && t.EndsAt != nil {
			line += ", done about " + t.EndsAt.In(r.Zone).Format("15:04")
		}
		line += ")"
	case switchlog.ForNow(unread):
		line += " (" + unread.Error() + ")"
	case sw.SwitchingTo != "":
		line += " (" + sw.SwitchingTo + " switching, "
		if at, err := time.Parse(time.RFC3339, sw.SwitchingDoneAt); err == nil {
			line += "done about " + at.In(r.Zone).Format("15:04") + ")"
		} else {
			line += "waiting for idle folders)"
		}
	case len(sw.OtherVersionIn) > 0 && running == r.Env.Version:
		line += " (" + api.OtherVersionWords(sw.OtherVersionIn) + ")"
	case lastFailed(last, r.Env.Version):
		line += " (the switch to " + last.To + " failed: " + last.Result.Stage
		if last.Result.Code != "" {
			line += ", " + last.Result.Code
		}
		line += ")"
	}
	r.Out.Line(0, 0, line)
	for _, l := range notKept(r, last) {
		r.Out.Line(2, 2, l.Text)
	}
	return api.ExitOK
}

// notKept is what the last switch, to the version that runs, could not keep as
// it was when it converted the data, as far as the user is to know it. A log
// that cannot be read says nothing.
func notKept(r *console.Run, j *switchlog.Journal) []switchlog.Line {
	if j == nil || j.Result == nil || j.Result.Outcome != switchlog.OutcomeDone || j.To != r.Env.Version {
		return nil
	}
	lines, _ := switchlog.ReadRecord(r.Env.Layout, j.ID)
	return switchlog.Told(lines)
}

// lastFailed says whether the last switch of versions failed and still says
// something of the version that runs: the one it returned to, or the one that
// stayed in place and did not start well.
func lastFailed(j *switchlog.Journal, running string) bool {
	if j == nil || j.Result == nil || j.Kind == switchlog.KindClaude || j.Result.Code == switchlog.CodeCancelled {
		return false
	}
	switch j.Result.Outcome {
	case switchlog.OutcomeReturned:
		return running == j.From
	case switchlog.OutcomeFailed:
		return running == j.From || running == j.To
	}
	return false
}

// versionAskTimeout is how long the version command waits for the warden to
// say whether a switch is under way.
//
//nestbox:fixed version_ask_timeout
const versionAskTimeout = time.Second

// switching asks the warden which newer version this host is switching to
// and when that should be done, as update reports them, and which folders'
// services still run another version than running, the warden's; empty when
// none, when the warden does not answer in time, or, for the switch, when this
// program is that version.
func switching(r *console.Run) (sw api.SwitchForm, running string) {
	none := api.SwitchForm{OtherVersionIn: []string{}}
	if r.Env.Client == nil || !releases.ValidVersion(r.Env.Version) {
		return none, ""
	}
	type answer struct {
		api.SwitchForm
		Version string `json:"version"`
	}
	got := make(chan answer, 1)
	ask := *r // an answer after the timeout writes to this run alone
	go func() {
		a := answer{SwitchForm: none}
		defer func() { got <- a }()
		resp, err := ask.Call("version_show", struct{}{})
		if err != nil || !resp.OK {
			return
		}
		var parts map[string]answer
		if json.Unmarshal(api.UpdateFields(resp.Data), &parts) == nil {
			a = parts["nestbox"]
		}
	}()
	t := r.Env.Clock.NewTimer(versionAskTimeout)
	defer t.Stop()
	select {
	case a := <-got:
		if a.OtherVersionIn == nil { // a warden that does not name them
			a.OtherVersionIn = none.OtherVersionIn
		}
		if !releases.ValidVersion(a.SwitchingTo) || releases.Compare(a.SwitchingTo, r.Env.Version) <= 0 {
			a.SwitchingTo, a.SwitchingDoneAt = "", ""
		}
		return a.SwitchForm, a.Version
	case <-t.C():
	}
	return none, ""
}

// PluginForm is the answer of nestbox plugin --json.
type PluginForm struct {
	Value      string `json:"value" doc:"full: sessions you open yourself load nestbox's plugin; off: they do not"`
	Registered bool   `json:"registered" doc:"whether Claude Code knows nestbox's local marketplace, from which the plugin is loaded"`
	Schema     int    `json:"schema" doc:"the version of this answer's form"`
	Host       string `json:"host" doc:"this host's name"`
	// NotRead is always empty: settings that cannot be read are an error.
	NotRead []string `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

// runPlugin says whether sessions opened by hand load nestbox's plugin, as
// Claude Code's user settings say.
func runPlugin(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	s, err := ccsettings.ReadHandPlugin(r.Env.Layout.UserSettings())
	if err != nil {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: err.Error() + "."})
	}
	if r.JSON {
		return r.EmitJSON(PluginForm{Value: s.Value(), Registered: s.Registered, Schema: console.Schema, Host: r.HostName(), NotRead: []string{}})
	}
	line := "Sessions you open yourself: " + s.Value()
	switch {
	case s.On:
		line += " (nestbox's tools and hooks)"
	case s.Registered:
		line += " (Claude Code knows nestbox's marketplace, but the plugin is not enabled)"
	}
	r.Out.Line(0, 0, line)
	return api.ExitOK
}

// runSetup runs install or uninstall through the program's setup steps.
func runSetup(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	_, purge := p.Flags["purge"]
	opts := console.SetupOptions{Purge: purge}
	if v := p.Flags["entry"]; len(v) > 0 {
		if opts.Entry = v[len(v)-1]; opts.Entry == "" {
			return r.Usage(&c, "--entry needs a path")
		}
	}
	if r.Env.Setup == nil {
		r.Errf("%s is not available here.", c.Name)
		return api.ExitError
	}
	opts.JSON = r.JSON
	if r.JSON && c.Name == "install" {
		opts.Install = &console.InstallForm{}
	}
	var names []string
	if c.Name == "install" && r.Env.Installed != nil {
		names = extension.Clashes(slices.Collect(maps.Keys(r.Env.Installed())), r.OwnWords)
	}
	if len(names) > 0 {
		return r.PrintError(&api.Error{Code: "extension_name_clash", Exit: api.ExitError, Message: fmt.Sprintf("nestbox %s has a command "+
			"of its own named %s, which an installed extension is named; run 'nestbox extensions remove %[2]s', then add it again with "+
			"--as <name>, before installing it", r.Env.Version, names[0])})
	}
	code, result, err := r.Env.Setup(c.Name, opts)
	if f := opts.Install; f != nil && f.Outcome != "" {
		f.Schema = console.Schema
		if r.Env.Host != nil {
			f.Host = r.Env.Host()
		}
		if shown := r.EmitJSON(f); shown != api.ExitOK {
			return shown
		}
		return code
	}
	switch {
	case err != nil && r.JSON:
		e := api.Error{Code: api.CodeInternal, Exit: code, Message: err.Error()}
		if code == api.ExitNotAllowed {
			e.Code = api.CodeNotAllowed
		}
		return r.PrintError(&e)
	case err != nil:
		r.Errf("%v", err)
	case r.JSON:
		return r.EmitResult(result, nil)
	}
	return code
}
