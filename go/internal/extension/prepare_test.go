package extension

import (
	"context"
	"errors"
	"fmt"
	"io"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func setupShell(ctx context.Context, body string, out io.Writer) string {
	return setup(ctx, []string{"/bin/sh", "-c", body}, "", []string{"PATH=/usr/bin:/bin"}, manifest.ThisHost(""), out)
}

// A set-up that is ended is asked to end first, and then nothing of what it started
// goes on.
func TestASetupIsEndedWithWhatItStarted(t *testing.T) {
	t.Parallel()
	progtest.Interruptible(t)
	w, next := progtest.Said(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 1)
	go func() {
		got <- setupShell(ctx, `trap 'echo asked; exit 1' TERM; sleep 300 >/dev/null 2>&1 & echo $!; echo $$; ps -o pgid= -p $$
i=0; while [ $i -lt 1000 ]; do i=$((i+1)); sleep 0.01; done`, w)
	}()
	left, pid, last := progtest.Child(t, next()), progtest.Child(t, next()), next()
	if group := strings.TrimSpace(last); group != strconv.Itoa(pid) {
		t.Errorf("group %s, want its own, %d", group, pid)
	}
	cancel()
	if why := clocktest.Receive(t, "the end of the set-up", got); !strings.Contains(why, "asked") {
		t.Errorf("%q", why)
	}
	progtest.Gone(t, "the set-up", pid)
	progtest.Gone(t, "what it started", left)
}

func TestWhatASetupLeavesRunningGoesOn(t *testing.T) {
	progtest.During(t, &setupStopWait, progtest.Short)
	progtest.Together(t, func(t *testing.T, code int, body string) {
		var out strings.Builder
		why := setupShell(context.Background(), body, &out)
		if (why == "") != (code == 0) || code != 0 && !strings.HasPrefix(why, "setup failed (exit 3)\n") {
			t.Errorf("%q", why)
		}
		if left := progtest.Child(t, out.String()); !progtest.Runs(left) {
			t.Error("what it left running was ended")
		}
	})
}

func TestASetupRunsInTheFolderItIsGiven(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if why := setup(context.Background(), []string{"/bin/sh", "-c", "pwd -P"}, dir, nil, manifest.ThisHost(""), &out); why != "" || out.String() != dir+"\n" {
		t.Errorf("%q in %q, want %q", why, out.String(), dir)
	}
}

func TestWhyASetupFailed(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	// Its last line alone is longer than what is kept.
	why := setupShell(context.Background(), fmt.Sprintf("echo first; head -c %d /dev/zero | tr '\\0' x; echo y; exit 2", tailMax), &out)
	if want := "setup failed (exit 2)\n    " + strings.Repeat("x", tailMax-2) + "y"; why != want || out.Len() != len("first\n")+tailMax+len("y\n") {
		t.Errorf("a long line: %d bytes of %d, %.60q", len(why), out.Len(), why)
	}
	if why := setupShell(context.Background(), "echo bad; kill -9 $$", &out); why != "setup was ended by a signal\n    bad" {
		t.Errorf("a signal: %q", why)
	}
	if why := setup(context.Background(), []string{"/no/such/program"}, "", nil, manifest.ThisHost(""), &out); why != "setup could not be started: /no/such/program: no such file or directory" {
		t.Errorf("a file that is not there: %q", why)
	}
	if why := setup(context.Background(), []string{"no-such-program-here"}, "", nil, manifest.ThisHost(""), &out); why !=
		`needs the program "no-such-program-here", which is not in PATH` {
		t.Errorf("a name that is not in PATH: %q", why)
	}
	for body, want := range map[string]string{
		"echo x":             "", // the file that holds it is full: no failure of the set-up
		"echo x; exit 2":     "setup failed (exit 2)\n    x",
		"echo x; kill -9 $$": "setup was ended by a signal\n    x",
	} {
		if why := setupShell(context.Background(), body, progtest.Refusing{}); why != want {
			t.Errorf("output that is not taken, %s: %q, want %q", body, why, want)
		}
	}
}

func TestEachEntryIsTriedInTurn(t *testing.T) {
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	dir := extdir.Dir(t, manifest.File, `[{"name": "none", "needs": ["no-such-program-here"]},
		{"name": "fails", "setup": ["sh", "-c", "for i in 1 2 3 4 5 6 7; do echo $i; done; exit 4"]},
		{"name": "empty", "setup": ["true"], "path": ["nothing"]},
		{"name": "works", "setup": ["sh", "-c", "test \"$XDG_DATA_HOME\" = \"$0\"", "`+filepath.Join(lay.ExtensionsShared(), "data")+`"], "path": ["bin"]}]`)
	m, err := manifest.Load(dir, manifest.ThisHost("0.3.0"))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	env, err := Prepare(context.Background(), lay, m, dir, manifest.ThisHost("0.3.0"), os.Environ(), &out)
	if err != nil || env != "works" || !strings.HasPrefix(out.String(), "1\n2\n") {
		t.Fatalf("%q %v %q", env, err, out.String())
	}
	m.Environment = m.Environment[:3]
	_, err = Prepare(context.Background(), lay, m, dir, manifest.ThisHost("0.3.0"), os.Environ(), &out)
	var pe *PrepareError
	if !errors.As(err, &pe) || len(pe.Reasons) != 3 || pe.Reasons[1] != "fails: setup failed (exit 4)\n    3\n    4\n    5\n    6\n    7" ||
		pe.Reasons[2] != `empty: the program "tool" is not in PATH` {
		t.Errorf("none works: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Prepare(ctx, lay, m, dir, manifest.ThisHost("0.3.0"), os.Environ(), &out); !errors.Is(err, ErrCancelled) {
		t.Errorf("interrupted: %v", err)
	}
}

// Both of a setup's outputs arrive in the order written.
func TestASetupsOutputsAreOne(t *testing.T) {
	var out strings.Builder
	why := setup(context.Background(), []string{"sh", "-c", "for i in 1 2 3; do echo o$i; echo e$i >&2; done; exit 3"}, t.TempDir(), os.Environ(), manifest.ThisHost("0.3.0"), &out)
	if out.String() != "o1\ne1\no2\ne2\no3\ne3\n" || why != "setup failed (exit 3)\n    e1\n    o2\n    e2\n    o3\n    e3" {
		t.Errorf("both outputs: %q %q", out.String(), why)
	}
}
