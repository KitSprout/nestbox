package sessions_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

const (
	named = "[DEBUG] [bridge:session] Transcript log: /x/bridge-transcript-cse_a.jsonl"
	ended = "[DEBUG] [bridge:session] sessionId=session_1 workId=cse_a exited status=completed duration=7m 9s"
	reply = `{"type":"assistant","timestamp":"2026-12-01T09:00:00Z","message":{"model":"large","usage":{"input_tokens":1,"output_tokens":2}}}`
)

// seeing keeps what the module tells of the capabilities of web's version.
func (w *world) seeing() *[]string {
	var got []string
	w.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(data any) {
		s := data.(core.CapabilitySeen)
		what := s.Version + " " + s.Folder + " " + s.Capability
		if !s.There {
			what += " is missing"
		}
		if !slices.Contains(got, what) {
			got = append(got, what)
		}
	}))
	return &got
}

func (w *world) record(pid, text string) {
	w.t.Helper()
	w.file(filepath.Join(w.Layout.ConfigDir, "sessions", pid+".json"), text)
}

func (w *world) file(path, text string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func TestWhatTheFilesOfASessionShow(t *testing.T) {
	t.Parallel()
	const record, lines, transcript = "2.1.360 web session_record", "2.1.360 web session_end_lines", "2.1.360 web transcript"
	run := func(w *world, d time.Duration) {
		w.sessionProc(700, "cse_a", coretest.Start)
		w.Signal("web", "cse_a", "SessionStart", nil)
		w.Advance(d)
	}
	ends := func(w *world) {
		w.proc.Remove(700)
		w.Advance(3 * time.Minute)
	}
	turn := func(w *world, text string) {
		path := filepath.Join(w.Layout.ConfigDir, "projects", "x", "s.jsonl")
		if text != "" {
			w.file(path, text)
		}
		w.sessionProc(700, "cse_a", coretest.Start)
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": path})
		w.writeCopy("cse_a", recStart, recUser, recResult)
		w.Signal("web", "cse_a", "Stop", map[string]any{"background_tasks": []any{}, "transcript_path": path})
		w.Advance(30 * time.Second)
	}
	for _, c := range []struct {
		what string
		do   func(w *world)
		want []string
	}{
		{"a record of the session", func(w *world) {
			w.record("700", `{"sessionId":"s","status":"idle","messagingSocketPath":"/x"}`)
			run(w, time.Minute)
		}, []string{record}},
		{"a record in another form", func(w *world) { w.record("700", `{"id":"s"}`); run(w, 3*time.Minute) }, []string{record + " is missing"}},
		{"no record for long", func(w *world) { run(w, 3*time.Minute) }, []string{record + " is missing"}},
		{"a record that is not whole yet", func(w *world) {
			w.record("700", `{"sessionId":"s"}`)
			run(w, 30*time.Second)
			w.record("700", `{"sessionId":"s","status":"idle","messagingSocketPath":"/x"}`)
			w.Advance(3 * time.Minute)
		}, []string{record}},
		{"no record yet", func(w *world) { run(w, 30*time.Second) }, nil},
		{"a session that ends and has none left", func(w *world) {
			w.record("700", `{"sessionId":"s","sta`)
			run(w, 3*time.Minute)
			_ = os.Remove(filepath.Join(w.Layout.ConfigDir, "sessions", "700.json"))
			w.Advance(20 * time.Second)
			ends(w)
		}, nil},
		{"the line of its end", func(w *world) {
			w.record("700", "{")
			w.serviceLog(named)
			run(w, 20*time.Second)
			w.serviceLog(ended)
			ends(w)
		}, []string{lines}},
		{"an end without a line", func(w *world) {
			w.record("700", "{")
			w.serviceLog(named)
			run(w, 20*time.Second)
			ends(w)
		}, []string{lines + " is missing"}},
		{"an end of a session that the log never named", func(w *world) { w.record("700", "{"); run(w, 20*time.Second); ends(w) }, nil},
		{"a transcript", func(w *world) { w.record("700", "{"); turn(w, reply+"\n") }, []string{transcript}},
		{"a transcript in another form", func(w *world) { w.record("700", "{"); turn(w, `{"kind":"reply"}`+"\n") }, []string{transcript + " is missing"}},
		{"a transcript whose last reply is of an earlier process", func(w *world) {
			w.record("700", "{")
			turn(w, strings.Replace(reply, "2026-12-01", "2026-11-01", 1)+"\n"+`{"kind":"reply"}`+"\n")
		}, nil},
		{"a turn that left no reply", func(w *world) { w.record("700", "{"); turn(w, `{"type":"ai-title","aiTitle":"T"}`+"\n") }, nil},
		{"no transcript", func(w *world) { w.record("700", "{"); turn(w, "") }, nil},
	} {
		w := newWorld(t, "2.1.360", nil)
		got := w.seeing()
		c.do(w)
		if !slices.Equal(*got, c.want) {
			t.Errorf("%s: told %q, want %q", c.what, *got, c.want)
		}
	}
}

// A process that never sent a signal, and a version that is known to keep records, are
// not looked at.
func TestOnlyWhatIsNotKnownIsLookedAt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.360", nil)
	got := w.seeing()
	w.record("700", `{"id":"s"}`)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Advance(time.Minute)
	if len(*got) != 0 {
		t.Errorf("a process without a signal: told %q", *got)
	}
	w.c.Contribute(core.CapabilityReader(func(_, name string) (claudecheck.Finding, bool) {
		return claudecheck.Finding{Capability: name, Result: claudecheck.Yes}, true
	}))
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(time.Minute)
	if len(*got) != 0 {
		t.Errorf("what is known: told %q", *got)
	}
}

// A service that is started again, and a warden that is, find in the log what the runs
// before wrote: a session whose end is there, or that another run left, shows nothing
// missing, whether it is taken up again or not.
func TestALogOfEarlierRunsShowsNoEndMissing(t *testing.T) {
	t.Parallel()
	const lost = "2.1.360 web session_end_lines is missing"
	for _, warden := range []bool{false, true} {
		for _, resumed := range []bool{false, true} {
			w := newWorld(t, "2.1.360", nil)
			w.record("700", "{")
			got := w.seeing()
			w.serviceLog(named)
			w.sessionProc(700, "cse_a", w.Clock.Now())
			w.Signal("web", "cse_a", "SessionStart", nil)
			w.Advance(20 * time.Second)
			w.proc.Remove(700)
			w.serviceLog(ended)
			if warden {
				w.Advance(20 * time.Minute)
				w.Restart()
				got = w.seeing()
				w.serviceUp()
			} else {
				w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateExited, PID: servicePID})
				w.Advance(time.Second)
				w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: servicePID, Start: w.Clock.Now()})
			}
			w.Advance(10 * time.Second)
			if resumed {
				w.serviceLog(named)
				w.sessionProc(701, "cse_a", w.Clock.Now())
			}
			w.Advance(5 * time.Minute)
			if slices.Contains(*got, lost) {
				t.Errorf("warden %v, resumed %v: told %q", warden, resumed, *got)
			}
		}
	}
}

// Whether the prices are there is told by a count of the tokens.
func TestACountShowsWhetherThereArePrices(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		`{"additionalModelCostsCache":{"m":{"inputTokens":1,"outputTokens":2}}}`: {"2.1.360  model_prices"},
		`{"additionalModelCostsCache":{"m":{"in":1}}}`:                           {"2.1.360  model_prices is missing"},
		`{}`: nil,
	} {
		w := newWorld(t, "2.1.360", nil)
		got := w.seeing()
		w.claudeInUse("2.1.360")
		w.file(w.Layout.GlobalConfig(), text)
		hour := w.Clock.Now().UTC().Truncate(time.Hour)
		_ = core.CountTokens(w.c, hour, hour.Add(time.Hour))
		w.Settle()
		if !slices.Equal(*got, want) {
			t.Errorf("%s: told %q, want %q", text, *got, want)
		}
	}
}
