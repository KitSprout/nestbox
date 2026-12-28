package core_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// serviceLog is the text of a service's log, "" when there is none.
func (r *recorded) serviceLog(of ipc.Service) string {
	r.t.Helper()
	b, err := os.ReadFile(r.Layout.ServiceLog(of.Parts()))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.t.Fatal(err)
	}
	return string(b)
}

// A service of any kind has what a run printed in a log of its own once the run ended
// without nestbox asking, whatever else has its name.
func TestEachServiceHasALogOfTheRunsThatEndedByThemselves(t *testing.T) {
	r := newRecorded(t)
	r.RunExtension("web")
	services := []ipc.Service{ipc.Folder("entry"), ipc.Folder("web"), ipc.Extension("web")}
	want := map[ipc.Service]string{}
	for i := range 5 {
		for _, of := range services {
			text := fmt.Sprintf("%s/%s, run %d", of.Kind, of.Name, i)
			pid := r.Keeper.PIDOf(of)
			r.Keeper.OutputOf(of, "\x1b[31m"+text+"\x1b[0m\r\n\x1b]0;a title\x07", "and an error\n\n")
			r.Keeper.ExitOf(of, i+1)
			r.Settle()
			want[of] += fmt.Sprintf("=== %s pid %d ended (exit %d)\n%s\n\nand an error\n", r.Clock.Now().UTC().Format(time.RFC3339), pid, i+1, text)
		}
		r.Advance(time.Minute)
	}
	for _, of := range services {
		if got := r.serviceLog(of); got != want[of] {
			t.Errorf("%v:\n%s\nwant\n%s", of, got, want[of])
		}
		if fi, err := os.Stat(r.Layout.ServiceLog(of.Parts())); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%v: %v, %v", of, fi, err)
		}
	}
	for _, typ := range []string{ipc.TypeRestart, ipc.TypeStop} {
		if err := r.Keeper.Send(ipc.Message{Type: typ, Service: ipc.Extension("web")}); err != nil {
			t.Fatal(err)
		}
		r.Settle()
	}
	if got := r.serviceLog(ipc.Extension("web")); got != want[ipc.Extension("web")] {
		t.Errorf("an end that was asked for is in the log:\n%s", got)
	}
}

// The end of a run that no warden heard of is in the log once, with the time it had.
func TestARunThatEndedWhileNoWardenRanIsInTheLogOnce(t *testing.T) {
	r := newRecorded(t)
	web := ipc.Folder("web")
	r.W.Close()
	at, pid := r.Clock.Now().Add(-time.Second), r.Keeper.PID("web")
	noted := ipc.ServiceProc{Service: web, State: ipc.StateExited, PID: pid, Start: at.Add(-time.Minute), Since: at, Signal: "killed"}
	r.Keeper.Records(ipc.Record{At: at, Kind: ipc.RecordServiceExited, Service: &web, Proc: &noted})
	r.Keeper.Output("web", "while nobody listened\n", "")
	r.Keeper.Exit("web", 7)
	r.Restart()
	r.Restart()
	want := fmt.Sprintf("=== %s pid %d ended (signal killed)\nwhile nobody listened\n", at.UTC().Format(time.RFC3339), pid)
	if got := r.serviceLog(web); got != want {
		t.Errorf("%q\nwant %q", got, want)
	}
}

// Runs that end one after another before the keeper gives their output stand in the
// order they ended, and a log that would pass the size is rotated without a loss.
func TestALogIsRotatedAtItsSizeAndKeepsTheOrderOfTheRuns(t *testing.T) {
	r := newRecorded(t)
	web := ipc.Folder("web")
	r.m.c.Services().SetLogFileBytes(1000)
	r.Keeper.Silent = true
	before := len(r.Keeper.Sent(ipc.TypeGetOutput))
	one := 1
	for i := range 12 {
		r.Keeper.Report(ipc.ServiceProc{Service: web, State: ipc.StateRunning, PID: 9000 + i})
		r.Keeper.Report(ipc.ServiceProc{Service: web, State: ipc.StateExited, ExitCode: &one})
	}
	r.Settle()
	asked := r.Keeper.Sent(ipc.TypeGetOutput)[before:]
	for i, m := range asked {
		pid := 9000 + i
		r.W.KeeperMessage(ipc.Message{Type: ipc.TypeOutput, ID: m.ID, CID: m.CID, Service: web, V: ipc.ProtocolVersion,
			Stdout: []byte(strings.Repeat("x", 200)), Runs: []ipc.OutputRun{{PID: pid}}})
	}
	r.Settle()
	files, _ := filepath.Glob(filepath.Join(r.Layout.ServiceLogs(web.Parts()), "service*.log"))
	if len(asked) != 12 || len(files) < 3 {
		t.Fatalf("%d outputs asked for, the files %v", len(asked), files)
	}
	last := r.Layout.ServiceLog(web.Parts())
	all, n := "", 0
	for _, f := range append(files, last) { // the copies, by their time and number
		if f == last && n == 0 {
			n++
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil || len(b) > 1000 {
			t.Errorf("%s: %d bytes, %v", f, len(b), err)
		}
		all += string(b)
	}
	for i := range 12 {
		if strings.Count(all, fmt.Sprintf(" pid %d ended", 9000+i)) != 1 {
			t.Errorf("run %d is not there once", i)
		}
	}
	b, _ := os.ReadFile(last)
	if !strings.Contains(string(b), " pid 9011 ") {
		t.Errorf("the last run is not in the log itself:\n%s", b)
	}
}

// A log that cannot be written is told, and the service goes on.
func TestALogThatCannotBeWrittenIsTold(t *testing.T) {
	r := newRecorded(t)
	web := ipc.Folder("web")
	if err := os.MkdirAll(r.Layout.ServiceLog(web.Parts()), 0o700); err != nil {
		t.Fatal(err)
	}
	r.Keeper.Exit("web", 1)
	r.Settle()
	if n := len(r.Logs.Find("", "core.service_log", "file_write", "")); n != 1 || r.Keeper.PID("web") == 0 {
		t.Errorf("told %d times; the service runs as %d", n, r.Keeper.PID("web"))
	}
}

// A run whose output the keeper does not give is in the log, and that it is missing is
// told. A start that was refused is no run.
func TestARunWhoseOutputIsRefusedIsInTheLogAndToldOf(t *testing.T) {
	r := newRecorded(t)
	web := ipc.Folder("web")
	r.Keeper.Silent = true
	before := len(r.Keeper.Sent(ipc.TypeGetOutput))
	one, refused := 1, ipc.ExitStartRefused
	pid := r.Keeper.PID("web")
	r.Keeper.Report(ipc.ServiceProc{Service: web, State: ipc.StateExited, ExitCode: &one})
	r.Keeper.Report(ipc.ServiceProc{Service: web, State: ipc.StateRunning, PID: 9001})
	r.Keeper.Report(ipc.ServiceProc{Service: web, State: ipc.StateExited, ExitCode: &refused})
	r.Settle()
	asked := r.Keeper.Sent(ipc.TypeGetOutput)[before:]
	if len(asked) != 1 {
		t.Fatalf("the output was asked for %d times", len(asked))
	}
	r.W.KeeperMessage(ipc.Message{Type: ipc.TypeAck, ID: asked[0].ID, V: ipc.ProtocolVersion, Code: "unknown_service", Error: "no such service"})
	r.Settle()
	if got := r.serviceLog(web); !strings.Contains(got, fmt.Sprintf(" pid %d ended (exit 1)", pid)) {
		t.Errorf("the log:\n%s", got)
	}
	if n := len(r.Logs.Find("", "core.service_log", "unknown_service", "")); n != 1 {
		t.Errorf("told %d times", n)
	}
}

// The debug log is where the launch spec that a service runs with has it.
func TestTheDebugLogOfAServiceIsWhereItsLaunchSpecHasIt(t *testing.T) {
	exe := "/c/claude"
	m := exeModule(&exe)
	begin := m.start
	m.start = func(c core.Core) error {
		err := begin(c)
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
			if folder == "web" {
				d.Args = append(d.Args, "--debug-file", "/older/web/debug.log")
			}
		}))
		return err
	}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, m)
	s := m.c.Services()
	if got := s.DebugLog("entry"); got != h.Layout.ServiceDebugLog("entry", "entry") {
		t.Errorf("the entry's %s", got)
	}
	if got := s.DebugLog("web"); got != "/older/web/debug.log" {
		t.Errorf("web's %s", got)
	}
}
