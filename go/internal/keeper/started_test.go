package keeper

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
)

// The file as a keeper writes it with one service up and two about to be started. The keeper
// that reads it can be of another version: the form stays, and what is new is passed over.
func TestTheFileOfTheStartsIsAsOtherVersionsReadIt(t *testing.T) {
	t.Parallel()
	path, sample := filepath.Join(t.TempDir(), "started.json"), filepath.Join("testdata", "keeper-started.json")
	at := time.Date(2027, 3, 2, 14, 10, 9, 0, time.UTC)
	s := statefile.NewStarted(path)
	web, notes := ipc.LaunchSpec{Service: ipc.Folder("web"), Exe: "/home/you/.local/share/nestbox/versions/claude/2.1.340/claude", Args: []string{"remote-control"}, Cwd: "/home/you/web"},
		ipc.LaunchSpec{Service: ipc.Extension("notes"), Exe: "/home/you/notes/run", Cwd: "/home/you/notes"}
	for _, err := range []error{s.Begin(&web, at), s.Runs(web.Service, statefile.Process{PID: 822, PGID: 822, Run: "1804169409.104233"}),
		s.Begin(&notes, at.Add(time.Second)), s.Begin(&web, at.Add(2*time.Second))} {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, _ := os.ReadFile(path)
	if os.Getenv("NESTBOX_WRITE_SAMPLES") == "1" {
		if err := os.WriteFile(sample, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want, err := os.ReadFile(sample); err != nil || string(got) != string(want) {
		t.Errorf("%v; the file is written as\n%s", err, got)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("its mode is %v (%v)", fi.Mode(), err)
	}
	if ps := statefile.ReadProcesses(sample); len(ps) != 1 || ps[0].PID != 822 {
		t.Errorf("it names the processes %+v", ps)
	}
	wants := []statefile.Start{
		{Service: notes.Service, Exe: notes.Exe, Args: []string{}, Cwd: notes.Cwd, At: at.Add(time.Second)},
		{Service: web.Service, Exe: web.Exe, Args: web.Args, Cwd: web.Cwd, At: at.Add(2 * time.Second)}}
	if st := statefile.ReadStarting(sample); !reflect.DeepEqual(st, wants) {
		t.Errorf("it names the starts %+v", st)
	}
	if err := s.Failed(notes.Service); err != nil {
		t.Fatal(err)
	}
	if st := statefile.ReadStarting(path); len(st) != 1 || st[0].Service != web.Service {
		t.Errorf("after one came to nothing: %+v", st)
	}
	for name, text := range map[string]string{
		"a later version's": `{"later": 1, "processes": [], "starting": [{"kind": "folder", "name": "web", "exe": "/x", "args": [], "cwd": "/w", "at": "2027-03-02T14:10:09Z", "later": {}}, {"kind": "folder", "name": "api"}]}`,
		"cut off":           `{"processes": [`, "empty": ``,
	} {
		if err := putFile(path, text); err != nil {
			t.Fatal(err)
		}
		if n := len(statefile.ReadStarting(path)); n != map[string]int{"a later version's": 1}[name] {
			t.Errorf("%s: %d starts", name, n)
		}
	}
}
