package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/laterpart"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/switchlog"
)

const (
	notRunning = "error: nestbox's background process is not running\n"
	later      = "Extensions: shown once nestbox runs."
)

// While the warden does not say which extensions there are, every command that
// needs them says why at once, exit 4, and the help shows all the rest.
func TestWithoutTheWardenAnExtensionsCommandsSayWhyAndTheHelpGoesOn(t *testing.T) {
	env := demo(t, nil)
	without := func(err error) console.Env {
		e := env
		e.Client = extWarden{t: t, lay: env.Layout, list: err}
		return e
	}
	for name, c := range map[string]struct {
		err    error
		errOut string
	}{
		"it does not run":           {wardenDown(""), notRunning},
		"it is of a version before": {&api.Error{Code: api.CodeUnknownOp, Exit: api.ExitUsage, Message: `nestbox has no operation "extensions_list".`}, "error: the nestbox that runs is of an earlier version, which cannot say what extensions there are; try again once the update has ended; 'nestbox version' shows it\n"},
	} {
		e := without(c.err)
		for _, args := range [][]string{{"demo", "list"}, {"demo", "list", "--all", "-q"}, {"demo"}, {"demo", "--help"}, {"extensions"}, {"extensions", "-v"}, {"help", "demo"}, {"help", "demo", "list"}, {"nope"}} {
			want := c.errOut
			if word := strings.TrimPrefix(strings.Join(args, " "), "help "); !strings.HasPrefix(word, "extensions") {
				word, _, _ = strings.Cut(word, " ")
				want = strings.Replace(want, "error: ", `error: "`+word+`" is no command of nestbox's own, and which extensions there are is not known: `, 1)
			}
			if code, out, errOut := runDemo(e, args...); code != api.ExitWardenDown || out != "" || errOut != want {
				t.Errorf("%s: %q: exit %d\n%s%s\nwant\n%s", name, args, code, out, errOut, want)
			}
		}
		code, out, _ := runDemo(e, "demo", "list", "--json")
		var failed struct{ Error api.Error }
		if err := json.Unmarshal([]byte(out), &failed); code != api.ExitWardenDown || err != nil || failed.Error.Code != console.CodeWardenDown || !strings.HasPrefix(failed.Error.Message, `"demo" is no command`) {
			t.Errorf("%s: as JSON: exit %d %s", name, code, out)
		}
		for _, args := range [][]string{{"help"}, {"help", "all"}} {
			if code, out, errOut := runDemo(e, args...); code != 0 || errOut != "" || strings.Count(out, later) != 1 || strings.Contains(out, "demo") ||
				!strings.Contains(out, "nestbox help <command>") {
				t.Errorf("%s: %q: exit %d\n%s%s", name, args, code, out, errOut)
			}
		}
	}
	// What is nestbox's own is told apart without asking, a word that only heads commands too.
	env.Decls[0].Command(decl.Command{Name: "autostart on", Synopsis: "nestbox autostart on", Kind: decl.CommandAction})
	for _, args := range [][]string{{"extensions", "nope"}, {"autostart"}, {"autostart", "nope"}, {"help", "autostart", "nope"}} {
		if code, _, errOut := runDemo(without(wardenDown("")), args...); code != api.ExitUsage || strings.Contains(errOut, "warden") {
			t.Errorf("%q: exit %d %s", args, code, errOut)
		}
	}
}

// Where nestbox is not installed there is no extension: a word is as unknown as before.
func TestWithoutNestboxAWordIsUnknownAndTheHelpNamesNoExtension(t *testing.T) {
	env := demo(t, nil)
	env.Client = extWarden{t: t, lay: env.Layout, list: wardenDown(console.CodeNotInstalled)}
	if code, _, errOut := runDemo(env, "nope"); code != api.ExitUsage || !strings.Contains(errOut, `unknown command "nope"`) {
		t.Errorf("exit %d %s", code, errOut)
	}
	if code, out, _ := runDemo(env, "help"); code != 0 || strings.Contains(out, "Extensions:") {
		t.Errorf("the help: exit %d\n%s", code, out)
	}
}

// During a switch of versions the reason is the switch.
func TestDuringASwitchAnExtensionsCommandNamesIt(t *testing.T) {
	env := demo(t, nil)
	coretest.PlantJournal(t, env.Layout, &switchlog.Journal{From: "0.3.0", To: "0.4.0"})
	env.Client = extWarden{t: t, lay: env.Layout, list: wardenDown("")}
	if code, _, errOut := runDemo(env, "demo", "list"); code != api.ExitWardenDown || !strings.Contains(errOut, "0.4.0") {
		t.Errorf("exit %d %s", code, errOut)
	}
}

// slowWarden accepts a request and does not answer until it is let go.
type slowWarden struct{ asked, end chan struct{} }

func (w slowWarden) Call(api.Request) (api.Response, error) {
	close(w.asked)
	<-w.end
	return api.Response{}, wardenDown("")
}

func TestTheHelpDoesNotWaitForAWardenThatDoesNotAnswer(t *testing.T) {
	env := demo(t, nil)
	w := slowWarden{make(chan struct{}), make(chan struct{})}
	defer close(w.end)
	clk := clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	env.Client, env.Clock = w, clk
	got := make(chan string, 1)
	go func() {
		_, out, _ := runDemo(env, "help")
		got <- out
	}()
	<-w.asked
	for {
		select {
		case out := <-got:
			if !strings.Contains(out, later) || !strings.Contains(out, "Others, listed by 'nestbox help all':") {
				t.Errorf("the help:\n%s", out)
			}
			return
		default:
			clk.Advance(100 * time.Millisecond) // its wait may begin after the request
		}
	}
}

// The list names every extension, whatever is wrong with one: its row says so.
func TestTheListHasARowForEachExtensionWhateverIsWrongWithOne(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	writeExtension(t, home, "broken", `{"interface": 1,`, nil)
	writeExtension(t, home, "newer", `{"interface": 2, "name": "newer", "version": "1.0.0", "brief": "b", "messages": {"send": "s"}, `+laterpart.Field+`}`, nil)
	for name, address := range map[string]string{"broken": "broken", "newer": "newer", "moved": "gone", "bare": "."} {
		if err := coretest.SaveExtension(env.Layout, name, extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: filepath.Join(home, address)}}); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errOut := runDemo(env, "extensions")
	if code != 0 || errOut != "" || strings.Count(out, "\n") != 6 {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	for name, want := range map[string]string{"broken": "broken  -  problem  -  ", "newer": "newer  1.0.0  problem  -  ",
		"moved": "is missing", "bare": "there is no nestbox-extension.json in ", "demo": "demo  1.0.0  problem"} {
		if !strings.Contains(out, "\n"+name+"  ") || !strings.Contains(out, want) {
			t.Errorf("%s: no row with %q:\n%s", name, want, out)
		}
	}
	if code, out, _ := runDemo(env, "help"); code != 0 || !strings.Contains(out, "  demo                        show a thing\n") ||
		strings.Count(out, "problem; run 'nestbox extensions' to see it") != 4 {
		t.Errorf("the help: exit %d\n%s", code, out)
	}
	for _, args := range [][]string{{"broken", "list"}, {"newer", "list"}, {"newer"}, {"help", "newer"}} {
		name := strings.TrimPrefix(strings.Join(args, " "), "help ")
		name, _, _ = strings.Cut(name, " ")
		if code, _, errOut := runDemo(env, args...); code != api.ExitError || !strings.HasPrefix(errOut, "error: "+name+" cannot be used: ") {
			t.Errorf("%q: exit %d %s", args, code, errOut)
		}
	}
}
