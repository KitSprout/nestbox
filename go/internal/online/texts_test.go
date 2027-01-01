package online

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/services"
	"nestbox/internal/ipc"
)

// textsOf keeps the newest report on the texts of folder a.
func textsOf(f *fixture) *services.Texts {
	var got services.Texts
	f.w.c.Publish(facts.SetClaudeVersion(ipc.Folder("a"), "2.1.360"))
	f.w.c.On(core.OnNotify(services.NotifyTexts, core.Report, func(data any) {
		if s := data.(services.Texts); s.Version == "2.1.360" {
			got = s
		}
	}))
	f.h.Settle()
	return &got
}

// textsFixture is a fixture, with the newest report on
// the texts of folder a.
func textsFixture(t *testing.T) (*textsHost, *services.Texts) {
	t.Helper()
	f := &textsHost{newFixture(t, nil)}
	return f, textsOf(f.fixture)
}

type textsHost struct{ *fixture }

// open says which processes of sessions run under the service of folder a.
func (f *textsHost) open(ids ...string) {
	f.w.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a", Running: ids})
	f.h.Settle()
}

// sessionLog writes the debug log of a session of folder a.
func (f *fixture) sessionLog(id string, lines ...string) string {
	f.t.Helper()
	service := f.h.Layout.ServiceDebugLog(ipc.Folder("a").Parts())
	path := filepath.Join(filepath.Dir(service), "debug-"+id+".log")
	text := ""
	for _, l := range lines {
		text += f.h.Clock.Now().UTC().Format("2006-01-02T15:04:05.000Z") + " " + l + "\n"
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return path
}

const (
	watched   = "[DEBUG] [bridge:watch] connecting -> connected"
	copied    = "[DEBUG] [bridge:session] Transcript log: /l/bridge-transcript-cse_a.jsonl"
	streamed  = "[DEBUG] SSETransport: Connected"
	beaten    = "[DEBUG] CCRClient: Heartbeat sent"
	otherLine = "[DEBUG] Another line"
)

func TestARunTellsWhichTextsItHoldsAndWhichAreDue(t *testing.T) {
	t.Parallel()
	session := func(f *textsHost, lines ...string) { f.open("cse_a"); f.sessionLog("cse_a", lines...) }
	for _, c := range []struct {
		what   string
		run    func(f *textsHost)
		online bool
		seen   []string
		due    []string
	}{
		{"all of a run without a session", func(f *textsHost) { f.connect("a"); f.debugLog("a", registered, watched) }, true,
			[]string{"bridge_registered", "bridge_watch", "debug_line", "status_connected"}, nil},
		{"all of a run with a session", func(f *textsHost) {
			f.connect("a")
			f.debugLog("a", registered, watched, copied)
			session(f, streamed, beaten)
		}, true, []string{"bridge_registered", "bridge_watch", "debug_line", "session_heartbeat_sent", "session_log_name", "status_connected",
			"stream_connected", "transcript_copy_named"}, []string{"session_heartbeat_sent", "session_log_name"}},
		{"a session that writes no known line", func(f *textsHost) {
			f.connect("a")
			f.debugLog("a", registered, watched)
			session(f, otherLine)
		}, true, []string{"bridge_registered", "bridge_watch", "debug_line", "session_log_name", "status_connected"},
			[]string{"session_heartbeat_sent", "session_log_name", "stream_connected", "transcript_copy_named"}},
		{"a log of another session name", func(f *textsHost) {
			f.connect("a")
			f.debugLog("a", registered, watched)
			f.open("cse_a")
		}, true, []string{"bridge_registered", "bridge_watch", "debug_line", "status_connected"}, []string{"session_log_name"}},
		{"a session that is closed", func(f *textsHost) {
			f.connect("a")
			f.debugLog("a", registered, watched)
			f.sessionLog("cse_a", otherLine)
		}, true, []string{"bridge_registered", "bridge_watch", "debug_line", "session_log_name", "status_connected"}, nil},
		{"a session whose process is not known by its id yet", func(f *textsHost) {
			f.connect("a")
			f.debugLog("a", registered, watched)
			f.open("pid:7")
			f.sessionLog("cse_a", otherLine)
		}, true, []string{"bridge_registered", "bridge_watch", "debug_line", "session_log_name", "status_connected"}, nil},
		{"a service log without the lines of its start", func(f *textsHost) { f.connect("a"); f.debugLog("a", otherLine) }, true,
			[]string{"debug_line", "status_connected"}, []string{"bridge_registered", "bridge_watch"}},
		{"a service log in another form", func(f *textsHost) { f.connect("a"); f.rawLog("a", "registered\n") }, true,
			[]string{"status_connected"}, []string{"bridge_registered", "bridge_watch", "debug_line"}},
		{"no log, as on a full disk", func(f *textsHost) { f.connect("a") }, true, []string{"status_connected"}, nil},
		{"no log of a service with a session, as on a full disk", func(f *textsHost) { f.connect("a"); f.open("cse_a") }, true,
			[]string{"status_connected"}, nil},
		{"a session whose process has ended", func(f *textsHost) {
			f.connect("a")
			f.debugLog("a", registered, watched)
			session(f, otherLine)
			f.h.Advance(2 * time.Minute)
			f.open()
		}, true, []string{"bridge_registered", "bridge_watch", "debug_line", "session_log_name", "status_connected"}, nil},
		{"an empty log", func(f *textsHost) { f.connect("a"); f.rawLog("a", "") }, true, []string{"status_connected"}, nil},
		{"other status lines", func(f *textsHost) {
			f.h.Keeper.Output("a", "Linked · box/a\n", "")
			f.debugLog("a", registered, watched)
		}, true,
			[]string{"bridge_registered", "bridge_watch", "debug_line"}, []string{"status_connected"}},
		{"no network", func(f *textsHost) { f.connect("a"); f.debugLog("a", registered, watched); f.net.down = true }, false,
			[]string{"bridge_registered", "bridge_watch", "debug_line", "status_connected"}, nil},
		{"cut off", func(f *textsHost) {
			f.h.Keeper.Output("a", "·✔︎· Connected · box/a\n·|· Reconnecting · retrying in 5s · disconnected 1m 0s\n", "")
			f.debugLog("a", registered, watched)
		}, false, []string{"bridge_registered", "bridge_watch", "debug_line", "status_connected", "status_reconnecting"}, nil}, // before it is started again
		{"nothing that can be read", func(f *textsHost) { f.h.Keeper.Output("a", "Linked · box/a\n", ""); f.rawLog("a", "registered\n") }, false, nil,
			[]string{"bridge_registered", "bridge_watch", "debug_line", "status_connected"}},
	} {
		t.Run(c.what, func(t *testing.T) { // each a host of its own
			t.Parallel()
			f, got := textsFixture(t)
			f.h.Advance(time.Second)
			c.run(f)
			if c.what == "cut off" {
				f.h.Advance(time.Minute)
			} else {
				f.h.Advance(5 * time.Minute)
			}
			seen, due := slices.Sorted(maps.Keys(got.Seen)), slices.Sorted(maps.Keys(got.Due))
			if got.Online != c.online || !slices.Equal(seen, c.seen) || !slices.Equal(due, c.due) {
				t.Errorf("online %v, seen %q, due %q\nwant %v, %q, %q", got.Online, seen, due, c.online, c.seen, c.due)
			}
		})
	}
}

// What a start wrote is missed only where the log still reaches back to it: not once a
// part of the log was taken away, and not for the older log that no run writes to.
func TestALineOfAStartIsMissedOnlyInAWholeLog(t *testing.T) {
	t.Parallel()
	var long []string
	for range 1 + debugTail>>16 {
		long = append(long, otherLine+strings.Repeat(" x", 1<<15))
	}
	for _, c := range []struct {
		what   string
		run    func(f *textsHost) // after the service's log and a session's hold no line of a start
		missed bool
	}{
		{"whole", func(*textsHost) {}, true},
		{"whole since the run began", func(f *textsHost) {
			before := f.h.Clock.Now().Add(-time.Hour).UTC().Format("2006-01-02T15:04:05.000Z") + " "
			for _, name := range []string{"debug.log", "debug-cse_a.log"} {
				path := filepath.Join(filepath.Dir(f.h.Layout.ServiceDebugLog(ipc.Folder("a").Parts())), name)
				b, err := os.ReadFile(path)
				if err != nil {
					f.t.Fatal(err)
				}
				text := strings.Join(long, "\n"+before)
				if err := os.WriteFile(path, []byte(before+text+"\n"+string(b)), 0o600); err != nil {
					f.t.Fatal(err)
				}
			}
		}, true},
		{"longer than what is read of it", func(f *textsHost) {
			f.debugLog("a", long...)
			f.sessionLog("cse_a", long...)
		}, false},
		{"emptied since, whether a copy lies beside it or not", func(f *textsHost) {
			f.h.Advance(5 * time.Minute)
			f.debugLog("a", otherLine)
			f.sessionLog("cse_a", otherLine)
		}, false},
		{"emptied since, beside the older log of earlier runs", func(f *textsHost) {
			f.h.Advance(5 * time.Minute)
			f.debugLog("a", otherLine)
			f.sessionLog("cse_a", otherLine)
			older := f.h.Layout.OlderServiceDebugLog("a")
			if err := os.MkdirAll(filepath.Dir(older), 0o700); err != nil {
				f.t.Fatal(err)
			}
			if err := os.WriteFile(older, []byte("2026-01-01T00:00:00.000Z "+otherLine+"\n"), 0o600); err != nil {
				f.t.Fatal(err)
			}
			at := f.h.Clock.Now().Add(-24 * time.Hour)
			if err := os.Chtimes(older, at, at); err != nil {
				f.t.Fatal(err)
			}
		}, false},
	} {
		f, got := textsFixture(t)
		f.h.Advance(time.Second)
		f.connect("a")
		f.debugLog("a", otherLine)
		f.open("cse_a")
		f.sessionLog("cse_a", otherLine)
		c.run(f)
		f.h.Advance(5 * time.Minute)
		for _, name := range []string{"bridge_registered", "transcript_copy_named", "stream_connected"} {
			if _, due := got.Due[name]; due != c.missed {
				t.Errorf("%s: %s is due: %v, want %v (%v)", c.what, name, due, c.missed, got.Due)
			}
		}
	}
}

// A session owes nothing until it is old enough to have written it.
func TestAYoungSessionOwesNothing(t *testing.T) {
	t.Parallel()
	f, got := textsFixture(t)
	f.h.Advance(time.Second)
	f.connect("a")
	f.debugLog("a", registered, watched)
	f.h.Advance(5 * time.Minute)
	f.open("cse_a")
	f.sessionLog("cse_a", otherLine)
	for _, c := range []struct {
		after time.Duration
		due   []string
	}{{45 * time.Second, []string{"session_log_name"}},
		{45 * time.Second, []string{"session_heartbeat_sent", "session_log_name", "stream_connected", "transcript_copy_named"}}} {
		f.h.Advance(c.after)
		if due := slices.Sorted(maps.Keys(got.Due)); !slices.Equal(due, c.due) {
			t.Errorf("after another %v: due %q, want %q", c.after, due, c.due)
		}
	}
}

// Of a run that a warden finds and whose start the keeper cannot tell it is not known
// what it wrote at its start; what a session goes on to write is due as before.
func TestARunWhoseStartIsNotKnownMissesNoLineOfAStart(t *testing.T) {
	t.Parallel()
	f, got := textsFixture(t)
	f.h.Advance(time.Second)
	f.connect("a")
	f.debugLog("a", otherLine)
	f.open("cse_a")
	f.sessionLog("cse_a", otherLine)
	f.h.Advance(5 * time.Minute)
	if got.Due["bridge_registered"].IsZero() || got.Due["stream_connected"].IsZero() {
		t.Fatalf("due before: %v", got.Due)
	}
	f.h.Restart()
	f.w.idle(core.EntryFolder, "a")
	f.open("cse_a")
	got = textsOf(f.fixture)
	f.h.Advance(time.Second)
	f.debugLog("a", otherLine)
	f.sessionLog("cse_a", otherLine)
	f.h.Advance(5 * time.Minute)
	if due := slices.Sorted(maps.Keys(got.Due)); !slices.Equal(due, []string{"session_heartbeat_sent", "session_log_name"}) {
		t.Errorf("due after: %q", due)
	}
}
