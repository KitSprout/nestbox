package cli

import (
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/extension"
	"nestbox/internal/releases"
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
// its journal or else by the warden, or the last one that failed. The line
// begins with the program's name and its version, by which v0.4.0 and the
// release's check read it.
func runVersion(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	to, words := console.SwitchOf(r.Env)
	done := ""
	if to == "" { // none by the journal; one that the warden names comes before the last that failed
		if to, done = switching(r); to != "" {
			words = ""
		}
	}
	if r.JSON {
		return r.EmitJSON(VersionForm{Version: r.Env.Version, Test: r.Env.TestBuild, Words: r.OwnWords,
			SwitchForm: api.SwitchForm{SwitchingTo: to, SwitchingDoneAt: done}, Schema: console.Schema})
	}
	line := "nestbox " + r.Env.Version
	switch {
	case words != "":
		line += " (" + words + ")"
	case to != "":
		line += " (" + to + " switching, "
		if at, err := time.Parse(time.RFC3339, done); err == nil {
			line += "done about " + at.In(r.Zone).Format("15:04") + ")"
		} else {
			line += "waiting for idle folders)"
		}
	}
	r.Out.Line(0, 0, line)
	return api.ExitOK
}

// versionAskTimeout is how long the version command waits for the warden to
// say whether a switch is under way.
const versionAskTimeout = time.Second

// switching asks the warden which newer version this host is switching to
// and when that should be done, as update reports them; "" when none, when
// the warden does not answer in time, or when this program is that version.
func switching(r *console.Run) (to, done string) {
	if r.Env.Client == nil || !releases.ValidVersion(r.Env.Version) {
		return "", ""
	}
	type answer struct{ To, Done string }
	got := make(chan answer, 1)
	go func() {
		var a answer
		defer func() { got <- a }()
		resp, err := r.Call("update", struct{}{})
		if err != nil || !resp.OK {
			return
		}
		var parts map[string]struct {
			To   string `json:"switching_to"`
			Done string `json:"switching_done_at"`
		}
		if json.Unmarshal(updateFields(resp.Data), &parts) == nil {
			a = answer{parts["nestbox"].To, parts["nestbox"].Done}
		}
	}()
	t := r.Env.Clock.NewTimer(versionAskTimeout)
	defer t.Stop()
	select {
	case a := <-got:
		if releases.ValidVersion(a.To) && releases.Compare(a.To, r.Env.Version) > 0 {
			return a.To, a.Done
		}
	case <-t.C():
	}
	return "", ""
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
	if names := extension.Clashes(r.Env.Layout, r.OwnWords); c.Name == "install" && len(names) > 0 {
		return r.PrintError(&api.Error{Code: "extension_name_clash", Exit: api.ExitError, Message: fmt.Sprintf("nestbox %s has a command "+
			"of its own named %s, which an installed extension is named; run 'nestbox extensions remove %[2]s', then add it again with "+
			"--as <name>, before installing it", r.Env.Version, names[0])})
	}
	code, result, err := r.Env.Setup(c.Name, opts)
	switch {
	case err != nil && r.JSON:
		e := api.Error{Code: api.CodeInternal, Exit: code, Message: err.Error()}
		switch code {
		case api.ExitNotAllowed:
			e.Code = api.CodeNotAllowed
		case api.ExitWardenDown:
			e.Code = console.CodeWardenDown
		}
		return r.PrintError(&e)
	case err != nil:
		r.Errf("%v", err)
	case r.JSON:
		return r.EmitJSON(map[string]string{"message": result})
	}
	return code
}
