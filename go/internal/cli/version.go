package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/extension"
	"nestbox/internal/switchlog"
	"nestbox/internal/textfmt"
)

// runVersion prints this program's version and, asked of the warden, how the versions of
// nestbox and of Claude Code stand; with --check once both were looked for. Without a
// warden that answers it says so, and the record of the last switch says how that stands.
// The first line begins with the program's name and its version.
func runVersion(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	_, check := p.Flags["check"]
	v, answered, err := versions(r, check)
	if check && err != nil {
		return r.CallFailed(err)
	}
	v.Version, v.Test, v.Words = r.Env.Version, r.Env.TestBuild, r.OwnWords
	path := r.Env.Layout.SwitchJournal()
	unread := ownSwitch(r, &v, answered)
	m := map[string]any{}
	data, _ := json.Marshal(v)
	_ = json.Unmarshal(data, &m)
	var missing []string
	if !answered {
		if missing = []string{"claude_code"}; v.Nestbox == nil {
			missing = append(missing, "nestbox")
		} else {
			own := m["nestbox"].(map[string]any)
			own["not_read"] = []string{"version", "outcome", "reason", "detail", "available", "mode", "last_check_at", "check_failed_since", "updated_by", "folders_on_other_version"}
			if own["last_switch"] == nil {
				own["not_read"] = append(own["not_read"].([]string), "last_switch")
			}
		}
	}
	m["not_read"] = missing
	data, _ = json.Marshal(m)
	if r.JSON {
		return r.Answer(c, data)
	}
	if err := textfmt.Version(data, r.Out, r.Zone); err != nil {
		return r.CallFailed(err)
	}
	if switchlog.ForNow(unread) {
		r.Out.Line(2, 2, "The record of the last switch, "+path+", could not be read: "+unread.Error()+".")
	}
	return api.ExitOK
}

// versionAskTimeout is how long the version command waits for the warden to
// say how the versions stand.
//
//nestbox:fixed version_ask_timeout
const versionAskTimeout = time.Second

// versions asks the warden how the versions stand; false when there is none, or none
// that answers in time. With check it waits for the checks to end.
func versions(r *console.Run, check bool) (v api.VersionForm, answered bool, err error) {
	if r.Env.Client == nil {
		return v, false, &api.Error{Code: "warden_down", Exit: api.ExitWardenDown, Message: "nestbox does not run, so nothing can be checked."}
	}
	type reply struct {
		v   api.VersionForm
		err error
	}
	got := make(chan reply, 1)
	ask := *r                   // an answer after the timeout writes to this run alone
	ask.Cmd = console.Command{} // the reply as it is: the answer is made here, with what this command knows itself
	go func() {
		var a reply
		defer func() { got <- a }()
		resp, err := ask.Call(opVersionShow, map[string]bool{"check": check})
		if a.err = err; err != nil {
			return
		}
		if !resp.OK {
			a.err = resp.Error
			return
		}
		a.err = json.Unmarshal(resp.Data, &a.v)
	}()
	if check {
		r.Note("Checking for new versions...")
		a := <-got
		return a.v, a.err == nil && a.v.Nestbox != nil, a.err
	}
	t := r.Env.Clock.NewTimer(versionAskTimeout)
	defer t.Stop()
	select {
	case a := <-got: // a warden of before answers in another form, without these
		return a.v, a.err == nil && a.v.Nestbox != nil, a.err
	case <-t.C():
	}
	return v, false, nil
}

// ownSwitch puts into v what the record of the last switch of nestbox says: a switch
// under way counts whatever the warden knows of it, the last one where it says none. The
// error says that the record cannot be read.
func ownSwitch(r *console.Run, v *api.VersionForm, answered bool) error {
	path := r.Env.Layout.SwitchJournal()
	j, err := switchlog.Read(path)
	underWay := switchlog.Current(path)
	if underWay == nil && (answered && v.Nestbox.LastSwitch != nil || j == nil || j.Result == nil || j.Kind == switchlog.KindClaude) {
		return err
	}
	if v.Nestbox == nil {
		v.Nestbox = &api.NestboxVersions{}
	}
	if underWay != nil {
		v.Nestbox.Switch = underWay.Form()
		return err
	}
	v.Nestbox.LastSwitch = j.EndedForm(r.Env.Layout)
	return err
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
