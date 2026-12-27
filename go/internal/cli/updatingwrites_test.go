package cli

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	sw "nestbox/internal/switching"
)

// notStored are the commands that the command line carries out itself and that
// write nothing into nestbox's stored data by themselves, each with why. A
// new one of its own belongs here or in writesStored.
var notStored = map[string]string{
	"version":              "it reads",
	"logs":                 "it reads",
	"diag perf":            "it reads",
	"diag bundle":          "its archive is not in the data location",
	"extensions":           "it reads",
	"extensions available": "it reads",
	"extensions check":     "it reads",
	"api send":             "the warden writes",
	"report":               "the warden writes",
	"report send":          "the warden writes",
	"install":              "it is a switch of its own, and the way to repair a host",
}

func TestNoCommandWritesStoredDataWhileItIsConverted(t *testing.T) {
	for name := range locals {
		if writesStored[name] == (notStored[name] != "") {
			t.Errorf("%s: say whether it writes stored data without the warden, in writesStored or in this test", name)
		}
	}
	args := map[string][]string{"extensions add": {"/nowhere"}, "extensions update": {"notes"}, "extensions set": {"notes"}, "extensions remove": {"notes"}}
	for _, stage := range []string{sw.StageFetch, sw.StageCheck, sw.StageBackup, sw.StageConvert, sw.StageKeeper, sw.StageStart, "later"} {
		w := newWarden(t)
		j := &sw.Journal{ID: "sw-1", Caller: sw.CallerInstall, Kind: sw.KindConversion, From: "0.4.1", To: "0.5.0", Stage: stage}
		put := func() {
			if err := sw.Write(w.h.Layout.SwitchJournal(), j); err != nil {
				t.Fatal(err)
			}
		}
		put()
		called := 0
		run := func(name string, more ...string) (int, string, string) {
			env := console.Env{Decls: w.h.W.Declarations(), Client: w, Layout: w.h.Layout, Terminal: true,
				Setup: func(string, console.SetupOptions) (int, string, error) { called++; return 0, "", nil }}
			var out, errOut strings.Builder
			env.Stdout, env.Stderr = &out, &errOut
			r := console.New(env, nil)
			c := console.Command{}
			c.Name = name
			return runCommand(r, c, append(slices.Clone(args[name]), more...)), out.String(), errOut.String()
		}
		refused := stage != sw.StageFetch && stage != sw.StageCheck
		for name := range writesStored {
			code, _, errOut := run(name)
			if got := code == api.ExitWardenDown && errOut == "error: nestbox is updating to 0.5.0 ("+stage+")\n"; got != refused {
				t.Errorf("%s in the stage %s: exit %d, %q", name, stage, code, errOut)
			}
		}
		if called != 0 && refused {
			t.Errorf("in the stage %s a step ran", stage)
		}
		if code, out, _ := run("version"); code != 0 || !strings.HasPrefix(out, "nestbox") {
			t.Errorf("version in the stage %s: exit %d, %q", stage, code, out)
		}
		j.End(sw.OutcomeDone, "", "", w.h.Clock.Now())
		put()
		if code, _, errOut := run("autostart on"); code != 0 {
			t.Errorf("once it has ended: exit %d, %q", code, errOut)
		}
	}
}
