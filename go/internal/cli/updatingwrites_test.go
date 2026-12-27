package cli

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
	"nestbox/internal/proc"
	sw "nestbox/internal/switching"
)

// notStored are the commands that the command line carries out itself and that
// write nothing into nestbox's stored data by themselves, each with why. A
// new one of its own belongs here or in heldBack.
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
}

func TestNoCommandWritesStoredDataWhileItIsConverted(t *testing.T) {
	for name := range locals {
		if (heldBack[name] != nil) == (notStored[name] != "") {
			t.Errorf("%s: say whether it writes stored data without the warden, in heldBack or in this test", name)
		}
	}
	args := map[string][]string{"extensions add": {"/nowhere"}, "extensions update": {"notes"}, "extensions set": {"notes"}, "extensions remove": {"notes"}}
	for _, stage := range []string{sw.StageFetch, sw.StageCheck, sw.StageBackup, sw.StageConvert, sw.StageKeeper, sw.StageStart, "later"} {
		w := newWarden(t)
		w.h.Proc.Add(proc.Info{PID: 812, UID: 1, Run: "a"})
		j := &sw.Journal{ID: "sw-1", Caller: sw.CallerInstall, Kind: sw.KindConversion, From: "0.4.1", To: "0.5.0", Stage: stage,
			Driver: &sw.Driver{PID: 812, Run: "a"}}
		put := func() {
			if err := sw.Write(w.h.Layout.SwitchJournal(), j); err != nil {
				t.Fatal(err)
			}
		}
		put()
		called := 0
		run := func(name string, more ...string) (int, string, string) {
			env := console.Env{Decls: w.h.W.Declarations(), Client: w, Layout: w.h.Layout, Terminal: true, Proc: w.h.Proc,
				Setup: func(string, console.SetupOptions) (int, string, error) { called++; return 0, "", nil }}
			var out, errOut strings.Builder
			env.Stdout, env.Stderr = &out, &errOut
			r := console.New(env, nil)
			c := console.Command{}
			c.Name = name
			return runCommand(r, c, append(slices.Clone(args[name]), more...)), out.String(), errOut.String()
		}
		refused := stage != sw.StageFetch && stage != sw.StageCheck
		for name := range heldBack {
			code, _, errOut := run(name)
			if got := code == api.ExitWardenDown && errOut == "error: nestbox is updating to 0.5.0 ("+stage+")\n"; got != refused {
				t.Errorf("%s in the stage %s: exit %d, %q", name, stage, code, errOut)
			}
		}
		if refused { // what goes on once nothing drives it is told, and by what
			driven := j.Driver
			for _, d := range []*sw.Driver{nil, {PID: 813, Run: "a"}} {
				j.Driver = d
				put()
				want := "error: nestbox is updating to 0.5.0 (" + stage + "), and nothing drives it: run 'nestbox install' to settle it\n"
				for name := range heldBack {
					code, _, errOut := run(name)
					if settles := name == "install" || name == "uninstall"; settles != (code == 0) || !settles && (code != api.ExitWardenDown || errOut != want) {
						t.Errorf("%s in the stage %s, driven by %+v: exit %d, %q", name, stage, d, code, errOut)
					}
				}
			}
			j.Driver, called = driven, 0
			put()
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

// install and uninstall settle a switch that nothing drives any more.
func TestInstallAndUninstallAreRefusedOnlyWhileTheSwitchsDriverRuns(t *testing.T) {
	for name, c := range map[string]struct {
		driver  *sw.Driver
		refused bool
	}{
		"a driver that runs":                        {&sw.Driver{PID: 812, Run: "a"}, true},
		"a driver that is gone":                     {&sw.Driver{PID: 813, Run: "a"}, false},
		"another process that has the driver's pid": {&sw.Driver{PID: 812, Run: "b"}, false},
		"no driver":                                 {nil, false},
	} {
		w := newWarden(t)
		w.h.Proc.Add(proc.Info{PID: 812, UID: 1, Run: "a"})
		j := &sw.Journal{ID: "sw-1", Caller: sw.CallerUpdate, Kind: sw.KindConversion, From: "0.4.1", To: "0.5.0", Stage: sw.StageConvert, Driver: c.driver}
		if err := sw.Write(w.h.Layout.SwitchJournal(), j); err != nil {
			t.Fatal(err)
		}
		for _, command := range []string{"install", "uninstall", "uninstall --purge"} { // the last never
			ran := false
			var out, errOut strings.Builder
			r := console.New(console.Env{Decls: w.h.W.Declarations(), Client: w, Layout: w.h.Layout, Terminal: true, Proc: w.h.Proc, Stdout: &out, Stderr: &errOut,
				Setup: func(string, console.SetupOptions) (int, string, error) { ran = true; return 0, "", nil }}, nil)
			cmd := console.Command{}
			words := strings.Fields(command)
			cmd.Name, cmd.Flags = words[0], []decl.Flag{{Name: "purge"}}
			code, want := runCommand(r, cmd, words[1:]), c.refused && len(words) == 1
			if refused := code == api.ExitWardenDown && errOut.String() == "error: nestbox is updating to 0.5.0 (convert)\n" && !ran; refused != want || ran == want {
				t.Errorf("%s, %s: exit %d, ran %v, %q", command, name, code, ran, errOut.String())
			}
		}
	}
}
