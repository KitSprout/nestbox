package online

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
)

// watching keeps what the module tells of the capabilities.
func watching(f *fixture) *[]core.CapabilitySeen {
	var got []core.CapabilitySeen
	f.w.c.Publish(facts.SetClaudeVersion(ipc.Folder("a"), "2.1.360"))
	f.h.Settle()
	f.w.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(data any) {
		s := data.(core.CapabilitySeen)
		if s.Folder == "a" && !slices.Contains(got, s) {
			got = append(got, s)
		}
	}))
	return &got
}

// debugLog writes the folder's debug log, each line stamped after the run began.
func (f *fixture) debugLog(folder string, lines ...string) {
	f.t.Helper()
	at := f.h.Clock.Now()
	text := ""
	for _, l := range lines {
		text += at.UTC().Format("2006-01-02T15:04:05.000Z") + " " + l + "\n"
	}
	f.rawLog(folder, text)
}

func (f *fixture) rawLog(folder, text string) {
	f.t.Helper()
	log := f.h.Layout.ServiceDebugLog(ipc.Folder(folder).Parts())
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(log, []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
	at := f.h.Clock.Now()
	if err := os.Chtimes(log, at, at); err != nil {
		f.t.Fatal(err)
	}
}

const registered = "[DEBUG] [bridge:init] Registered, server environmentId=env_1"

func TestARunShowsWhichOfItsTwoWaysIsGone(t *testing.T) {
	t.Parallel()
	seen := func(capability string, there bool) core.CapabilitySeen {
		return core.CapabilitySeen{Version: "2.1.360", Capability: capability, Folder: "a", There: there}
	}
	other := "·✔︎· Linked · box/a\n"
	for _, c := range []struct {
		what   string
		run    func(f *fixture)
		state  string
		want   []core.CapabilitySeen
		online time.Duration // how long it runs
	}{
		{"both are there", func(f *fixture) { f.connect("a"); f.debugLog("a", registered) }, StateOnline,
			[]core.CapabilitySeen{seen(capStatusLines, true), seen(capDebugLog, true)}, 5 * time.Minute},
		{"other status lines", func(f *fixture) { f.h.Keeper.Output("a", other, ""); f.debugLog("a", registered) }, StateOnline,
			[]core.CapabilitySeen{seen(capDebugLog, true), seen(capStatusLines, false)}, 5 * time.Minute},
		{"not yet time enough", func(f *fixture) { f.h.Keeper.Output("a", other, ""); f.debugLog("a", registered) }, StateOnline,
			[]core.CapabilitySeen{seen(capDebugLog, true)}, 2 * time.Minute},
		{"another form of the log", func(f *fixture) { f.connect("a"); f.rawLog("a", "registered as env_1\n") }, StateOnline,
			[]core.CapabilitySeen{seen(capStatusLines, true), seen(capDebugLog, false)}, 5 * time.Minute},
		{"other lines in the log", func(f *fixture) { f.connect("a"); f.debugLog("a", "[DEBUG] [bridge:start] Enrolled") }, StateOnline,
			[]core.CapabilitySeen{seen(capStatusLines, true), seen(capDebugLog, false)}, 5 * time.Minute},
		{"no log at all, as on a full disk", func(f *fixture) { f.connect("a") }, StateOnline,
			[]core.CapabilitySeen{seen(capStatusLines, true)}, 5 * time.Minute},
		{"an empty log", func(f *fixture) { f.connect("a"); f.rawLog("a", "") }, StateOnline,
			[]core.CapabilitySeen{seen(capStatusLines, true)}, 5 * time.Minute},
		{"neither", func(f *fixture) { f.h.Keeper.Output("a", other, ""); f.rawLog("a", "registered\n") }, StateOnline, nil, 5 * time.Minute},
		{"it never registered", func(f *fixture) { f.debugLog("a", "[DEBUG] [bridge:start] begins") }, StateDown, nil, 5 * time.Minute},
		{"no network", func(f *fixture) {
			f.h.Keeper.Output("a", other, "")
			f.debugLog("a", registered)
			f.net.down = true
		}, StateDown, []core.CapabilitySeen{seen(capDebugLog, true)}, 5 * time.Minute},
	} {
		f := newFixture(t, nil)
		got := watching(f)
		f.h.Advance(time.Second)
		c.run(f)
		f.h.Advance(c.online)
		if !slices.Equal(*got, c.want) {
			t.Errorf("%s: told %+v, want %+v", c.what, *got, c.want)
		}
		if v := f.verdict("a"); v.State != c.state {
			t.Errorf("%s: %+v, want %s", c.what, v, c.state)
		}
	}
}

// That a way is gone is told after two looks a while apart, with nothing between them
// that speaks against it, and only of a young run whose output is all there.
func TestAWayIsGoneOnlyAfterTwoLooksAtAYoungRun(t *testing.T) {
	t.Parallel()
	const wait = 3 * time.Minute
	type look struct {
		at            time.Duration
		offline, cut  bool // no network; the beginning of the output is no longer kept
		without, want string
	}
	for what, looks := range map[string][]look{
		"two looks":                    {{at: wait}, {at: wait + signalInterval, want: capStatusLines}},
		"too soon after the first":     {{at: wait}, {at: wait + signalInterval - time.Second}},
		"too soon after the start":     {{at: wait - 2*signalInterval}, {at: wait - time.Second}},
		"an old run":                   {{at: 2*wait + time.Second}, {at: 3 * wait}},
		"the network went between":     {{at: wait}, {at: wait + 15*time.Second, offline: true}, {at: wait + signalInterval}},
		"output that is cut":           {{at: wait, cut: true}, {at: wait + signalInterval, cut: true}, {at: 2 * wait, cut: true}},
		"a log that was never written": {{at: wait, without: capDebugLog}, {at: wait + signalInterval, without: capDebugLog}},
	} {
		f := newFixture(t, nil)
		got := watching(f)
		s := f.m.state("a")
		for _, l := range looks {
			in := inputs{Now: s.started.Add(l.at), Started: s.started, Wait: wait, Probe: probeOK, Debug: debugSignals{Written: true, Told: true, Registered: true}}
			if l.offline {
				in.Probe = probeFailed
			}
			if l.without == capDebugLog {
				in.Connected, in.Debug = true, debugSignals{}
			}
			f.m.see("a", s, in, !l.cut)
			f.h.Settle()
			missing := ""
			for _, c := range *got {
				if !c.There {
					missing = c.Capability
				}
			}
			if missing != l.want {
				t.Errorf("%s, after %v: %q is told missing, want %q", what, l.at, missing, l.want)
			}
		}
	}
}

// Without status lines a break of the log's own connection does not count by itself:
// a healthy service has them too, and a failed heartbeat tells of a real one.
func TestWithoutStatusLinesAFailedHeartbeatTellsThatAServiceIsCutOff(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	in := inputs{Now: now, Started: now.Add(-time.Hour), Probe: probeOK, Debug: debugSignals{Readable: true, Registered: true, CutSince: now.Add(-time.Minute)}}
	if j := judge(in); j.State != StateOnline {
		t.Errorf("a break alone: %+v", j)
	}
	in.Debug.LastFailure = now.Add(-time.Minute)
	if j := judge(in); j.State != StateDown || j.Reason != reasonUnreachable {
		t.Errorf("a failed heartbeat: %+v", j)
	}
}
