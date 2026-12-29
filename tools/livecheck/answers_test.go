package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// answersFake plays the answers other programs read, and what a program
// without a terminal may do.
type answersFake struct {
	unattended bool // the setting
	// restarts are when each new process of the work folder starts, lag after the
	// order; until then the one before goes on, online. overlapped: one was ordered
	// while another was to come.
	restarts   []time.Time
	lag        time.Duration
	overlapped bool
	// Faults to play: asksAnyway has add --yes ask, yesBy is who the change
	// then says confirmed it, open lets a program restart without the setting,
	// all lets it restart everything, idle has a restart restart nothing,
	// deaf has one ordered at a terminal do nothing, stuck keeps the setting on,
	// row and tokens stand in for those of the answers, noMemory leaves the
	// memory folder out.
	asksAnyway, open, all, idle, deaf, stuck, noMemory bool
	yesBy, row, tokens                                 string
}

// secretSetting is in the account's own settings file.
const secretSetting = "hunter2"

// restart orders one.
func (a *answersFake) restart(now time.Time) {
	if n := len(a.restarts); n > 0 && now.Before(a.restarts[n-1]) {
		a.overlapped = true
	}
	a.restarts = append(a.restarts, now.Add(a.lag))
}

// lastRestart is told in whole seconds, as the status tells it.
func (a *answersFake) lastRestart(short string, now time.Time) any {
	for _, at := range slices.Backward(a.restarts) {
		if short == workName && !at.After(now) {
			return map[string]any{"at": at.UTC().Truncate(time.Second), "reason": "requested"}
		}
	}
	return nil
}

// unattended is the setting's row in settings --json.
func (w *world) unattended() map[string]any {
	return map[string]any{"key": unattendedKey, "value": w.answers.unattended, "level": "host"}
}

// answer answers those commands; the world is locked.
func (w *world) answer(line string, c Cmd) (Result, bool) {
	a := &w.answers
	ok := func(out string) (Result, bool) { return Result{Stdout: out}, true }
	refuse := func(why string) (Result, bool) {
		return Result{Code: 3, Stderr: "error: Not done: this command needs a terminal of your own" + why + "\n"}, true
	}
	switch {
	case line == "settings --json":
		b, _ := json.Marshal(map[string]any{"schema": 3, "nestbox": []any{w.unattended(), map[string]any{"key": trialKey, "value": "1m", "level": "host"}}})
		return ok(string(b))
	case strings.HasPrefix(line, "settings set "+unattendedKey+" "):
		if !c.Terminal {
			return refuse("")
		}
		a.unattended = strings.HasSuffix(line, " true") || a.stuck
		return Result{Stdout: "Set " + unattendedKey + "? [y/N] y\r\n", Answered: 1}, true
	case line == "settings --folder work --json", line == "settings --folder work --verbose --json":
		return ok(w.workSettings(strings.Contains(line, "--verbose")))
	case line == "restart --all" && !c.Terminal && !a.all:
		return refuse("")
	case strings.HasPrefix(line, "restart ") && !c.Terminal:
		if !a.unattended && !a.open {
			return refuse("; run it in your own terminal on the host, or turn on " + unattendedKey + " to let programs on this host do it.")
		}
		if !a.idle {
			a.restart(w.l.clk.Now())
		}
		return ok("work is restarting.\n")
	case line == "report --json":
		tokens := a.tokens
		if tokens == "" {
			tokens = `{"state":"ok","reason":null,"rows":[{"model":"m","cost_usd":0.25},{"model":"new","cost_usd":null}]}`
		}
		return ok(`{"schema":1,"kind":"report","host":{"name":"nb-live"},"logins":{"rows":[{"organization":"Example Org"}]},"tokens":` + tokens + "}")
	}
	return Result{}, false
}

// workSettings is the answer about the work folder, from the file the run
// wrote.
func (w *world) workSettings(verbose bool) string {
	path := w.l.workSettings()
	b, err := os.ReadFile(path)
	must(w.t, err)
	var set map[string]string
	must(w.t, json.Unmarshal(b, &set))
	row := func(key string, value, count any, levels ...string) map[string]any {
		return map[string]any{"key": key, "value": value, "count": count, "levels": append([]string{}, levels...)}
	}
	model := row("model", nil, nil)
	if set["model"] != "" {
		model = row("model", set["model"], nil, "shared")
	}
	rows := []any{row("sandbox.enabled", false, nil), row("permissions.deny", nil, 0), model, row("crossSessionInbound", nil, nil)}
	if w.answers.row != "" {
		rows = append(rows, json.RawMessage(w.answers.row))
	}
	cc := map[string]any{"rows": rows}
	if verbose {
		in := []any{}
		for key, value := range set {
			if key != "autoMemoryDirectory" || !w.answers.noMemory {
				in = append(in, map[string]any{"key": key, "value": value})
			}
		}
		cc["files"] = []any{
			map[string]any{"path": w.l.cfg.Home + "/.claude/settings.json", "level": "user", "settings": []any{map[string]any{"key": "env.TOKEN", "value": secretSetting}}},
			map[string]any{"path": realPath(path), "level": "shared", "settings": in},
		}
	}
	out, _ := json.Marshal(map[string]any{"schema": 3, "host": "nb-live", "folder": workName, "claude_code": cc})
	return string(out)
}

// The expiring folder is added without a question, the answers are read after
// the add and the usage, and a program restarts the work folder only between
// the setting's two changes, before the expiry is waited for; what is the
// account's stays out of the capture.
func TestTheAnswersAndTheProgramsStepsInAWholeRun(t *testing.T) {
	for _, model := range []string{"", "haiku"} {
		w, l := newWorld(t)
		l.cfg.Model = model
		if code := l.Run(context.Background()); code != 0 {
			t.Fatalf("exit %d; failed: %v", code, l.failed)
		}
		order := []string{"nestbox add " + l.p.Expire + " --expires 3m --expire-action remove --yes", "nestbox changes --all --json",
			"nestbox settings --folder work --json", "nestbox settings --folder work --verbose --json", "nestbox restart work --now",
			"nestbox restart work --now", "nestbox settings set actions.unattended true", "nestbox settings --json", "nestbox restart work --now",
			"nestbox restart --all", "nestbox settings set actions.unattended false", "nestbox usage", "nestbox report --json",
			"nestbox events --all --json", "nestbox install"}
		if at := inOrder(w.calls, order); at != "" {
			t.Fatalf("out of order at %q:\n%s", at, strings.Join(w.calls, "\n"))
		}
		if w.answers.unattended {
			t.Error("the setting was left on")
		}
		cap := captureOf(l)
		for _, want := range []string{"the report has 2 rows of tokens, 1 of them with a cost", "shared, with autoMemoryDirectory " + jsonText(realPath(l.p.Memory))} {
			if !strings.Contains(cap, want) {
				t.Errorf("the capture lacks %q", want)
			}
		}
		for _, private := range []string{secretSetting, "Example Org"} {
			if strings.Contains(cap, private) {
				t.Errorf("the capture holds %q", private)
			}
		}
	}
}

// A restart is over once the new process is online: while the one before still answers
// nothing else is ordered, and two restarts within one second, which the status gives
// one time, are not taken for one.
func TestARestartIsWaitedForUntilTheNewProcessIsOnline(t *testing.T) {
	for _, lag := range []time.Duration{0, 300 * time.Millisecond, 7 * time.Second} {
		w, l := newWorld(t)
		w.answers.lag = lag
		if code := l.Run(context.Background()); code != 0 || w.answers.overlapped {
			t.Errorf("a new process after %s: exit %d, ordered while one was to come %v; failed: %v", lag, code, w.answers.overlapped, l.failed)
		}
	}
	w, l := newWorld(t)
	w.answers.deaf = true
	if code := l.Run(context.Background()); code != 1 || !strings.Contains(strings.Join(l.failed, "\n"), "restart: work is restarted not within") {
		t.Errorf("a restart that does nothing: exit %d; failed: %v", code, l.failed)
	}
}

// A restart is ordered only where the one before is known, and an interrupt ends its waits.
func TestARestartIsNotOrderedOrWaitedForInVain(t *testing.T) {
	w, l := newWorld(t) // nothing is installed: the status does not answer
	if out := l.beforeRestart(); len(out) != 1 || !strings.Contains(out[0], "the last restart of work is known not within") {
		t.Errorf("no status: %q", out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.ctx = ctx
	began := w.l.clk.Now()
	if out := l.restarted(); len(out) != 1 || !strings.Contains(out[0], "interrupted") || w.l.clk.Now().Sub(began) > statusPoll {
		t.Errorf("interrupted: %q after %s", out, w.l.clk.Now().Sub(began))
	}
}

// What is wrong in these steps fails them, and the steps go on; the setting is
// put back all the same.
func TestTheAnswersAndTheProgramsStepsFail(t *testing.T) {
	for name, c := range map[string]struct {
		fault func(w *world)
		want  string
	}{
		"--yes asks":            {func(w *world) { w.answers.asksAnyway = true }, "add --yes asked a question"},
		"--yes is not recorded": {func(w *world) { w.answers.yesBy = "terminal" }, "confirmed by terminal; expected applied, by --yes"},
		"a row that was not read": {func(w *world) {
			w.answers.row = `{"key":"k","value":null,"count":null,"levels":["managed"],"not_read":["value"]}`
		}, "the row k was not read"},
		"a row that lost its value":        {func(w *world) { w.answers.row = `{"key":"k","value":null,"count":null,"levels":["user"]}` }, "the row k, set by [user], has neither a value nor a count"},
		"the memory folder is not found":   {func(w *world) { w.answers.noMemory = true }, "with autoMemoryDirectory not set, not shared with"},
		"a program needs no setting":       {func(w *world) { w.answers.open = true }, "exit code 0, expected 3"},
		"a program restarts everything":    {func(w *world) { w.answers.all = true }, "what a program without a terminal may do: exit code 0, expected 3"},
		"a program's restart does nothing": {func(w *world) { w.answers.idle = true }, "work is restarted not within"},
		"the setting stays on":             {func(w *world) { w.answers.stuck = true }, "actions.unattended is false not within"},
		"the tokens could not be read":     {func(w *world) { w.answers.tokens = `{"state":"unavailable","reason":"read_failed","rows":[]}` }, "the report's tokens are unavailable, not ok: read_failed"},
	} {
		t.Run(name, func(t *testing.T) {
			w, l := newWorld(t)
			c.fault(w)
			if code := l.Run(context.Background()); code != 1 || !strings.Contains(strings.Join(l.failed, "\n"), c.want) {
				t.Errorf("exit %d; no failure saying %q: %v", code, c.want, l.failed)
			}
			if !w.called("nestbox settings set actions.unattended false") || !w.called("nestbox remove work") {
				t.Error("the setting was not put back, or the steps ended")
			}
		})
	}
}

// The model the run wrote has to be the value in effect, from the folder's
// shared file.
func TestTheModelsRow(t *testing.T) {
	_, l := newWorld(t)
	l.cfg.Model = "haiku"
	for row, fine := range map[string]bool{
		`{"key":"model","value":"haiku","count":null,"levels":["shared"]}`: true,
		`{"key":"model","value":"opus","count":null,"levels":["shared"]}`:  false,
		`{"key":"model","value":"haiku","count":null,"levels":["user"]}`:   false,
		`{"key":"sandbox.enabled","value":false,"count":null,"levels":[]}`: false,
	} {
		p := l.rowProblems(fmt.Sprintf(`{"schema":3,"folder":"work","claude_code":{"rows":[%s]}}`, row))
		if (len(p) == 0) != fine {
			t.Errorf("%s: %v", row, p)
		}
	}
	if p := l.rowProblems(`{"schema":1,"folder":"work"}`); len(p) != 2 {
		t.Errorf("another form: %v", p)
	}
}

// The cost of each row is a number or null, one at least a number; a report
// without rows is no fault.
func TestCostProblems(t *testing.T) {
	for rows, want := range map[string]string{
		``:                                  "",
		`{"cost_usd":0},{"cost_usd":null}`:  "",
		`{"cost_usd":null}`:                 "none of the 1 rows",
		`{"cost_usd":1.5},{"calls":1}`:      "the row 2 of the report's tokens has no cost_usd",
		`{"cost_usd":1.5},{"cost_usd":"1"}`: "the cost_usd of the row 2 of the report's tokens is neither a number nor null",
	} {
		_, _, p := costProblems(`{"tokens":{"state":"ok","rows":[` + rows + `]}}`)
		if got := strings.Join(p, "\n"); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", rows, got, want)
		}
	}
}
