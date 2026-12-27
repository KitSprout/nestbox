package keeper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/switching"
)

// The target of a switch in these tests is this test binary, placed as the
// executable of the new version. Beside it lie the list of a set (the sample
// both versions read) and, for each command, a file that says what the command
// does once it has done its work:
//
//	(no file)     exits 0
//	fail <line>   writes the line to its error output and exits 1; a copy is
//	              left without its list
//	hold          notes that it is there and waits for a file; ends when its
//	              standard input closes
//	live-on       as hold, but does not end when its standard input closes
//	hang          as live-on, for ever, with a process of its own group
//	leave-behind  starts a process of a group of its own that keeps its output
//	              open, and exits 0
//	bury-journal  puts a folder in the journal's place, which cannot be replaced
//	wedge         puts a folder where a file is to be put back and exits 1

const (
	oldVersion = "0.4.1"
	newVersion = "0.5.0"
	viaVersion = "0.4.5"
	setID      = "set-20270302T141007Z-0.4.1"
)

// switchCall is one run of the stand-in, as it notes it.
type switchCall struct {
	Argv      []string
	Dir       string
	PID, PGID int
	Env       []string
}

func callsFile(l layout.Layout) string { return filepath.Join(l.Home, "switch-calls") }

// switchStandIn runs this test binary as `nestbox switch backup|convert
// --journal <path>` under the contract of these commands.
func switchStandIn() int {
	if len(os.Args) != 5 || os.Args[3] != "--journal" {
		fmt.Fprintf(os.Stderr, "stand-in target: started with %q\n", os.Args)
		return 2
	}
	what, journal := os.Args[2], os.Args[4]
	l := layout.Layout{Data: filepath.Dir(filepath.Dir(journal))}
	l.Home = filepath.Dir(l.Data)
	beside := filepath.Dir(os.Args[0])
	dir, _ := os.Getwd()
	b, _ := json.Marshal(switchCall{Argv: os.Args, Dir: dir, PID: os.Getpid(), PGID: syscall.Getpgrp(), Env: os.Environ()})
	if f, err := os.OpenFile(callsFile(l), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%s\n", b)
		f.Close()
	}
	do, _ := os.ReadFile(filepath.Join(beside, what+".do"))
	verb, line, _ := strings.Cut(string(do), " ")
	release, err := switching.Lock(context.Background(), realClock, l)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stand-in target: %v\n", err)
		return 2
	}
	defer release()
	if j, err := switching.Read(journal); err != nil || j == nil || j.Stage != what {
		fmt.Fprintf(os.Stderr, "stand-in target: the journal %+v is not at %s (%v)\n", j, what, err)
		return 2
	}
	fmt.Printf("%s begins\n", what)
	if what == "backup" {
		list, _ := os.ReadFile(filepath.Join(beside, switching.ListName))
		if verb == "fail" {
			list = nil
		}
		err = standInBackup(l, list)
	} else {
		err = standInConvert(l, filepath.Base(beside))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "stand-in target: %v\n", err)
		return 2
	}
	held := filepath.Join(beside, what+".held")
	switch verb {
	case "fail":
		fmt.Fprintf(os.Stderr, "reading\n%s\n\n", line)
		return 1
	case "hold", "live-on":
		fmt.Fprintln(os.Stderr, "still working")
		closed := make(chan struct{})
		if verb == "hold" {
			go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(closed) }()
		}
		_ = putFile(held, "")
		for {
			if _, err := os.Stat(filepath.Join(beside, what+".go")); err == nil {
				return 0
			}
			select {
			case <-closed:
				return 9
			case <-within(2 * time.Millisecond):
			}
		}
	case "hang":
		fmt.Fprintln(os.Stderr, "still working")
		other := exec.Command("/bin/sleep", "600")
		_ = other.Start()
		_ = putFile(held, fmt.Sprint(other.Process.Pid))
		for {
			<-within(time.Hour)
		}
	case "leave-behind":
		other := exec.Command("/bin/sleep", "600")
		other.Stdout, other.Stderr, other.SysProcAttr = os.Stdout, os.Stderr, proc.NewGroup(nil)
		_ = other.Start()
		_ = putFile(held, fmt.Sprint(other.Process.Pid))
	case "bury-journal":
		_ = os.Remove(journal)
		_ = os.MkdirAll(filepath.Join(journal, "in-the-way"), 0o700)
	case "wedge":
		_ = os.Remove(l.HostSettings())
		_ = os.MkdirAll(filepath.Join(l.HostSettings(), "in-the-way"), 0o700)
		fmt.Fprintln(os.Stderr, "it broke")
		return 1
	}
	return 0
}

// The data that a switch converts, as it is before.
var oldData = map[string]string{
	"state/nestbox.db":             "old database",
	"config/host.toml":             "schema = 1\n",
	"extensions/notes/record.json": "old record",
}

// standInBackup copies the data into the set, its list last; without a list
// the set stays unfinished.
func standInBackup(l layout.Layout, list []byte) error {
	set := l.BackupSet(setID)
	for p := range oldData {
		b, err := os.ReadFile(filepath.Join(l.Data, p))
		if err != nil {
			return err
		}
		if err := putFile(filepath.Join(set, "files", p), string(b)); err != nil {
			return err
		}
	}
	if list == nil {
		return nil
	}
	return putFile(filepath.Join(set, switching.ListName), string(list))
}

// standInConvert changes every file of the data and adds some.
func standInConvert(l layout.Layout, version string) error {
	for p := range oldData {
		b, err := os.ReadFile(filepath.Join(l.Data, p))
		if err != nil {
			return err
		}
		if err := putFile(filepath.Join(l.Data, p), string(b)+" converted by "+version); err != nil {
			return err
		}
	}
	for _, p := range []string{l.DB() + "-wal", l.DB() + "-shm", l.RulesSettings()} {
		if err := putFile(p, "made by "+version); err != nil {
			return err
		}
	}
	return nil
}

// putFile writes path in one step, so that whoever waits for it never reads a
// part of it.
func putFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.new", path, os.Getpid())
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func mustPut(t *testing.T, path, text string) {
	t.Helper()
	if err := putFile(path, text); err != nil {
		t.Fatal(err)
	}
}

// switchLayout is a data location of the old version with its data, its own
// executable and the new version's placed, and bin/nestbox at the old one.
func switchLayout(t *testing.T) layout.Layout {
	t.Helper()
	l := newLayout(t)
	for p, text := range oldData {
		mustPut(t, filepath.Join(l.Data, p), text)
	}
	mustPut(t, filepath.Join(l.Data, "config", "folders.toml"), "schema = 1\n[folder.a]\n")
	repoint(t, l.Bin(), linkKeeper(t, l, oldVersion))
	placeTarget(t, l, newVersion)
	return l
}

// placeTarget places the stand-in as version ver, with the sample list.
func placeTarget(t *testing.T, l layout.Layout, ver string) string {
	t.Helper()
	exe := linkKeeper(t, l, ver)
	mustPut(t, filepath.Join(filepath.Dir(exe), switching.ListName), string(sampleFile(t, switching.ListName)))
	return exe
}

func sampleFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "switching", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// tell says what the stand-in of version ver does at the end of what.
func tell(t *testing.T, l layout.Layout, ver, what, do string) {
	t.Helper()
	mustPut(t, filepath.Join(l.NestboxDir(ver), what+".do"), do)
}

// waitHeld waits until the stand-in of ver is held at the end of what and
// returns what it noted.
func waitHeld(t *testing.T, l layout.Layout, ver, what string) string {
	t.Helper()
	var b []byte
	eventually(t, ver+" held in "+what, func() bool {
		var err error
		b, err = os.ReadFile(filepath.Join(l.NestboxDir(ver), what+".held"))
		return err == nil
	})
	return string(b)
}

// heldPID is the process that the stand-in has noted there.
func heldPID(t *testing.T, l layout.Layout, ver, what string) int {
	t.Helper()
	pid, err := strconv.Atoi(waitHeld(t, l, ver, what))
	if err != nil || pid <= 1 {
		t.Fatalf("the process noted by %s in %s: %d, %v", ver, what, pid, err)
	}
	return pid
}

func letGo(t *testing.T, l layout.Layout, ver, what string) {
	t.Helper()
	mustPut(t, filepath.Join(l.NestboxDir(ver), what+".go"), "")
}

func switchCalls(t *testing.T, l layout.Layout) []switchCall {
	t.Helper()
	b, err := os.ReadFile(callsFile(l))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var out []switchCall
	for line := range strings.Lines(string(b)) {
		if !strings.HasSuffix(line, "\n") {
			break // still being written
		}
		var c switchCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

// dataNow is every file of the data location that a switch may change, the
// sets included, with its mode and content.
func dataNow(t *testing.T, l layout.Layout) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range []string{"state", "config", "extensions"} {
		err := filepath.WalkDir(filepath.Join(l.Data, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || p == l.SwitchJournal() || p == l.SwitchLock() {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			b, err := os.ReadFile(p)
			rel, _ := filepath.Rel(l.Data, p)
			out[rel] = fmt.Sprintf("%v %s", fi.Mode(), b)
			return err
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	return out
}

func checkData(t *testing.T, l layout.Layout, want map[string]string) {
	t.Helper()
	if got := dataNow(t, l); !reflect.DeepEqual(got, want) {
		t.Errorf("the data is not as it was:\ngot  %q\nwant %q", got, want)
	}
	if _, err := os.Lstat(l.BackupSet(setID)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the set is still there (%v)", err)
	}
}

// writeJournal writes the sample journal at stage, without a driver, changed
// by edit.
func writeJournal(t *testing.T, l layout.Layout, stage string, edit func(*switching.Journal)) *switching.Journal {
	t.Helper()
	var j switching.Journal
	if err := json.Unmarshal(sampleFile(t, "switch.json"), &j); err != nil {
		t.Fatal(err)
	}
	j.Driver, j.Stage, j.Since = nil, stage, nil
	if edit != nil {
		edit(&j)
	}
	if err := switching.Write(l.SwitchJournal(), &j); err != nil {
		t.Fatal(err)
	}
	return &j
}

func readJournal(t *testing.T, l layout.Layout) *switching.Journal {
	t.Helper()
	j, err := switching.Read(l.SwitchJournal())
	if err != nil || j == nil {
		t.Fatalf("the journal: %v, %v", j, err)
	}
	return j
}

// checkResult fails unless the journal ended so; detail is a part of it, ""
// for none at all.
func checkResult(t *testing.T, l layout.Layout, outcome, stage, code, detail string) {
	t.Helper()
	r := readJournal(t, l).Result
	if r == nil || r.Outcome != outcome || r.Stage != stage || r.Code != code || !strings.Contains(r.Detail, detail) || detail == "" && r.Detail != "" {
		t.Errorf("the result %+v, want %s at %s, %q with %q", r, outcome, stage, code, detail)
	}
}
