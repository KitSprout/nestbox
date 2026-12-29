package launch_test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/ipc"
)

const (
	recordOfNone = `{"sessionId":"","environmentId":"env_1","source":"standalone","pid":7}`
	recordOfB    = `{"sessionId":"cse_b","environmentId":"env_1","source":"standalone","pid":7}`
	recordOfA    = `{"sessionId":"session_a","environmentId":"env_1","source":"standalone","pid":7}`
)

// firstWorld has the folder web, whose session cse_b is to be open first. The record of its
// service is that of one that starts with no session.
func firstWorld(t *testing.T, content string) (w *world, record string) {
	t.Helper()
	w = newWorldWith(t, []string{"web"}, func(w *world) {
		w.keeps, w.first = claudecheck.Yes, claudecheck.Yes
		w.start = func(c core.Core) { c.Contribute(core.FirstChooser(func(f string) string { return w.chosen[f] })) }
	})
	record = w.record("web", "bridge-pointer.host.json")
	w.put(record, content)
	w.chosen = map[string]string{"web": "cse_b"}
	return w, record
}

func (w *world) record(folder, name string) string {
	return filepath.Join(w.h.Layout.ClaudeProjectDir(w.project(folder)), name)
}

func (w *world) put(path, content string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) holds(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

func (w *world) online(state string) {
	w.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: state}))
	w.h.Settle()
}

func TestTheSessionIsNamedWhileTheServiceIsStopped(t *testing.T) {
	t.Parallel()
	w, record := firstWorld(t, recordOfNone)
	if err := os.Chmod(record, 0o640); err != nil {
		t.Fatal(err)
	}
	w.h.Settle()
	w.h.Advance(time.Minute)
	if got := w.holds(record); got != recordOfNone {
		t.Fatalf("written while the service runs: %s", got)
	}
	w.put(record+".nestbox", "half") // of a warden that ended while it wrote
	pid := w.h.Keeper.PID("web")
	w.h.Keeper.Lingers = true
	w.restartNow("web")
	if got := w.holds(record); got != recordOfNone {
		t.Fatalf("written while the service stops: %s", got)
	}
	w.h.Keeper.EndStopped()
	w.h.Settle()
	if got := w.holds(record); got != recordOfB {
		t.Fatalf("after its stop: %s", got)
	}
	if got := w.h.Keeper.PID("web"); got == 0 || got == pid {
		t.Fatalf("not started again: pid %d, was %d", got, pid)
	}
	if info, err := os.Stat(record); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("its mode: %v, %v", info.Mode(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(record), "*nestbox*")); len(left) != 0 {
		t.Errorf("left behind: %q", left)
	}
	// By when it is open is known once the folder is online.
	if got := records.NamedFirst(w.c, "web"); !maps.Equal(got, records.Named{"cse_b": {}}) {
		t.Fatalf("named: %+v", got)
	}
	w.online("online")
	until := w.h.Clock.Now().Add(3 * time.Minute)
	w.h.Advance(time.Minute)
	w.online("starting")
	w.online("online")
	if got := records.NamedFirst(w.c, "web"); len(got) != 1 || !got["cse_b"].Equal(until) {
		t.Fatalf("online: %+v, want until %s", got, until)
	}
	w.c.Publish(facts.SetSession("cse_b", &facts.Session{ID: "cse_b", Folder: "web"}))
	w.h.Settle()
	if got := records.NamedFirst(w.c, "web"); len(got) != 0 {
		t.Errorf("open: %+v", got)
	}
}

// What the running service wrote since stays: it is named once for each stop.
func TestTheSessionIsNamedOnceForEachStop(t *testing.T) {
	t.Parallel()
	w, record := firstWorld(t, recordOfNone)
	w.restartNow("web")
	w.put(record, recordOfNone) // Claude Code writes it anew as it starts
	w.c.Services().InvalidateSpecs()
	w.h.Advance(time.Minute)
	if got := w.holds(record); got != recordOfNone {
		t.Errorf("while it runs: %s", got)
	}
	w.h.Keeper.Exit("web", 1) // the keeper starts it again by itself
	w.h.Settle()
	if got := w.holds(record); got != recordOfNone {
		t.Errorf("after a crash: %s", got)
	}
	w.restartNow("web")
	if got := w.holds(record); got != recordOfB {
		t.Errorf("the next restart: %s", got)
	}
	w.chosen["web"] = ""
	w.put(record, recordOfA)
	restarts := len(w.h.Keeper.Sent(ipc.TypeRestart))
	w.restartNow("web")
	if got := len(w.h.Keeper.Sent(ipc.TypeRestart)); got != restarts+1 {
		t.Errorf("a restart with none to name is no longer one step")
	}
	if got := w.holds(record); got != recordOfA {
		t.Errorf("with none to name: %s", got)
	}
	if got := records.NamedFirst(w.c, "web"); len(got) != 1 {
		t.Errorf("the session that did not open is forgotten and would be named again: %+v", got)
	}
	w.chosen["web"] = "cse_c"
	w.restartNow("web")
	if got := records.NamedFirst(w.c, "web"); len(got) != 2 {
		t.Errorf("another one named forgets the first: %+v", got)
	}
	w.chosen["web"] = ""
	w.h.Signal("web", "cse_c", "SessionStart", map[string]string{"source": "resume"})
	w.h.Signal("web", "cse_b", "SessionStart", map[string]string{"source": "resume"})
	if got := records.NamedFirst(w.c, "web"); len(got) != 0 {
		t.Errorf("the user opened it: %+v", got)
	}
}

func TestARecordThatIsNotAsKnownIsLeftAlone(t *testing.T) {
	t.Parallel()
	for what, plant := range map[string]func(w *world, record string){
		"another form":  func(w *world, record string) { w.put(record, `{"first": "cse_a", "environmentId": "env_1"}`) },
		"half written":  func(w *world, record string) { w.put(record, recordOfNone[:30]) },
		"empty":         func(w *world, record string) { w.put(record, "") },
		"far too large": func(w *world, record string) { w.put(record, recordOfNone+strings.Repeat(" ", 70<<10)) },
		"not there":     func(w *world, record string) { os.Remove(record) },
		"a folder": func(w *world, record string) {
			os.Remove(record)
			if err := os.Mkdir(record, 0o700); err != nil {
				w.t.Fatal(err)
			}
		},
		"a link": func(w *world, record string) {
			own := filepath.Join(w.root, "own.json")
			w.put(own, recordOfNone)
			os.Remove(record)
			if err := os.Symlink(own, record); err != nil {
				w.t.Fatal(err)
			}
		},
		"one that may not be written": func(w *world, record string) {
			if err := os.Chmod(record, 0o400); err != nil {
				w.t.Fatal(err)
			}
		},
		"a version that has no such record": func(w *world, _ string) { w.first = claudecheck.No },
	} {
		w, record := firstWorld(t, recordOfNone)
		plant(w, record)
		was, info := w.holds(record), ""
		if i, err := os.Lstat(record); err == nil {
			info = i.Mode().String()
		}
		pid := w.h.Keeper.PID("web")
		w.restartNow("web")
		if got := w.h.Keeper.PID("web"); got == 0 || got == pid {
			t.Errorf("%s: the service is not started again: pid %d, was %d", what, got, pid)
		}
		if got := w.holds(record); got != was {
			t.Errorf("%s: %.200s, was %.200s", what, got, was)
		}
		if i, err := os.Lstat(record); err == nil && i.Mode().String() != info {
			t.Errorf("%s: it is %s, was %s", what, i.Mode(), info)
		}
		w.h.RestartKeeper() // the way on which the file is looked at whatever a restart is
		w.h.Settle()
		if got := w.holds(record); got != was {
			t.Errorf("%s: after a boot %.200s, was %.200s", what, got, was)
		}
		if got := records.NamedFirst(w.c, "web"); len(got) != 0 {
			t.Errorf("%s: %+v counts as named", what, got)
		}
	}
}

// A service that starts with a session has a record of its own, and one that is a single
// session none that nestbox writes.
func TestTheRecordIsThatOfTheWayTheServiceStarts(t *testing.T) {
	t.Parallel()
	w, host := firstWorld(t, recordOfNone)
	one := w.record("web", "bridge-pointer.json")
	w.put(one, recordOfA)
	w.writeSettings("", "[[folder]]\nshort = \"web\"\npath = \"/w\"\ncreate_session = true\n")
	w.restartNow("web")
	if got := w.holds(one); got != strings.Replace(recordOfA, "session_a", "cse_b", 1) || w.holds(host) != recordOfNone {
		t.Errorf("with a session: %s, and the other %s", got, w.holds(host))
	}
	w.put(one, recordOfA)
	w.writeSettings("", "[[folder]]\nshort = \"web\"\npath = \"/w\"\nspawn = \"session\"\n")
	w.restartNow("web")
	if w.holds(one) != recordOfA || w.holds(host) != recordOfNone {
		t.Errorf("a service of one session: %s, %s", w.holds(one), w.holds(host))
	}
	if !slices.Contains(w.spec("web").Args, "session") {
		t.Error("it does not start as one session")
	}
}

// The keeper has just begun, as after a boot, and starts what the warden wants; a folder
// that is not to start is not written for.
func TestTheSessionIsNamedAsTheKeeperBegins(t *testing.T) {
	t.Parallel()
	w, record := firstWorld(t, recordOfNone)
	w.h.RestartKeeper()
	w.h.Settle()
	if got := w.holds(record); got != recordOfB {
		t.Errorf("after a boot: %s", got)
	}
	w, record = firstWorld(t, recordOfNone)
	w.h.SetEnabled("web", false)
	w.h.Settle()
	w.h.Advance(time.Hour)
	if got := w.holds(record); got != recordOfNone {
		t.Errorf("while it is disabled: %s", got)
	}
	w.h.SetEnabled("web", true)
	w.h.Settle()
	if got := w.holds(record); got != recordOfB {
		t.Errorf("enabled again: %s", got)
	}
}

// A crash is no reason to give up the wait: its end is kept.
func TestTheWaitForTheSessionOutlastsACrash(t *testing.T) {
	t.Parallel()
	w, _ := firstWorld(t, recordOfNone)
	w.restartNow("web")
	w.online("online")
	named := maps.Clone(records.NamedFirst(w.c, "web"))
	w.h.Keeper.Exit("web", 1)
	w.h.Settle()
	w.online("starting")
	w.online("online")
	if got := records.NamedFirst(w.c, "web"); !maps.Equal(got, named) || got["cse_b"].IsZero() {
		t.Errorf("after a crash: %+v, was %+v", got, named)
	}
}

// While the keeper waits to start a crashed service again, and while the service is held,
// its record is left alone: the first starts at a time that the warden does not know.
func TestNothingIsNamedWhileTheServiceIsHeldOrWaitsAfterACrash(t *testing.T) {
	t.Parallel()
	w, record := firstWorld(t, recordOfNone)
	w.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateBackoff})
	w.c.Services().InvalidateSpecs()
	w.h.Settle()
	w.c.Servers().Start("web")
	if got := w.holds(record); got != recordOfNone {
		t.Errorf("after a crash: %s", got)
	}

	w, record = firstWorld(t, recordOfNone)
	w.c.Services().Hold(ipc.Folder("web"), "login_invalid")
	w.h.Settle()
	w.c.Servers().Stop("web")
	w.h.Settle()
	w.c.Services().InvalidateSpecs()
	w.h.Settle()
	if got := w.holds(record); got != recordOfNone || w.h.Keeper.PID("web") != 0 {
		t.Fatalf("held: %s", got)
	}
	w.c.Services().Release(ipc.Folder("web"), "login_invalid")
	w.h.Settle()
	if got := w.holds(record); got != recordOfB || w.h.Keeper.PID("web") == 0 {
		t.Errorf("no longer held: %s", got)
	}
}

// Claude Code takes up the session of a fresh record alone, so that one which names the
// session already, as after a start that came to nothing, is written again at the start.
func TestARecordThatNamesTheSessionAlreadyIsWrittenFresh(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"a restart", "a boot"} {
		w, record := firstWorld(t, strings.Replace(recordOfB, "cse_b", "session_b", 1)) // the other form of its id
		old := clock.Real().Now().Add(-5 * time.Hour)
		if err := os.Chtimes(record, old, old); err != nil {
			t.Fatal(err)
		}
		if start == "a boot" {
			w.h.RestartKeeper()
			w.h.Settle()
		} else {
			w.restartNow("web")
		}
		info, err := os.Stat(record)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().After(old.Add(time.Hour)) {
			t.Errorf("%s: it is still of %s", start, info.ModTime())
		}
		if got := w.holds(record); got != strings.Replace(recordOfB, "cse_b", "session_b", 1) {
			t.Errorf("%s: it holds %s", start, got)
		}
		if got := records.NamedFirst(w.c, "web"); len(got) != 1 {
			t.Errorf("%s: named %+v", start, got)
		}
	}
}

// A start that is still to come hours after the record was written, as where the service is
// held for want of a network, or waits for its folder or for another service.
func TestARecordIsWrittenAgainForAStartThatComesHoursLater(t *testing.T) {
	t.Parallel()
	for what, c := range map[string]struct{ waits, starts func(w *world) }{
		"held": {
			func(w *world) { w.c.Services().Hold(ipc.Folder("web"), "login_invalid") },
			func(w *world) { w.c.Services().Release(ipc.Folder("web"), "login_invalid") },
		},
		"asked for by itself": {func(*world) {}, func(w *world) { w.c.Servers().Start("web") }},
		"sent anew":           {func(*world) {}, func(w *world) { w.c.Services().InvalidateSpecs() }},
	} {
		w, record := firstWorld(t, recordOfNone)
		w.h.Keeper.Refuse = &ipc.Message{Type: ipc.TypeAck, Code: "not_now", Error: "not now"} // so nothing starts
		w.h.RestartKeeper()
		w.h.Settle()
		if got := w.holds(record); got != recordOfB {
			t.Fatalf("%s: before the start: %s", what, got)
		}
		c.waits(w)
		w.h.Settle()
		w.h.Clock.Advance(5 * time.Hour)
		old := clock.Real().Now().Add(-5 * time.Hour)
		if err := os.Chtimes(record, old, old); err != nil {
			t.Fatal(err)
		}
		w.h.Keeper.Refuse = nil
		c.starts(w)
		w.h.Settle()
		if info, err := os.Stat(record); err != nil || !info.ModTime().After(old.Add(time.Hour)) {
			t.Errorf("%s: at the start it is still of %s, %v", what, info.ModTime(), err)
		}
	}
}
