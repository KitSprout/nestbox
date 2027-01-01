// Package progtest lets a test watch the programs that it starts: what they tell, which
// of their processes run, and that nothing of them stays when the test ends.
package progtest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/proc"
)

// Fifo is a named pipe a program tells the test something through: line gives
// its next line, once there is one. It is open for both ways from the start, so
// that neither end waits for the other to open it.
func Fifo(t *testing.T) (path string, line func() string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "said")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skip(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return path, reading(t, f)
}

// reading gives the lines of f one by one, each once it is there.
func reading(t *testing.T, f *os.File) func() string {
	r := bufio.NewReader(f)
	return clocktest.Lines(t, "a line of the program", func() (string, error) {
		s, err := r.ReadString('\n')
		return strings.TrimSuffix(s, "\n"), err
	})
}

// Said is a pipe a program tells the test something with: next gives its next
// line, once there is one.
func Said(t *testing.T) (w *os.File, next func() string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return w, reading(t, r)
}

// Child reads the process id a program told; what has it is killed when the test
// ends.
func Child(t *testing.T, line string) int {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 1 {
		t.Fatalf("no process id: %q", line)
	}
	t.Cleanup(func() {
		if Runs(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return pid
}

// Runs says whether the process is there and has not ended.
func Runs(pid int) bool {
	i, err := proc.System().Get(pid)
	return err == nil && !i.Ended
}

// Gone waits until pid has ended.
func Gone(t *testing.T, what string, pid int) {
	t.Helper()
	for range 1000 {
		if !Runs(pid) {
			return
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 5*time.Millisecond)
	}
	t.Errorf("%s still runs", what)
}

// During gives what is a value for a test, which is not a parallel one.
func During[T any](t *testing.T, what *T, value T) {
	was := *what
	t.Cleanup(func() { *what = was })
	*what = value
}

// Short is a wait that a test waits out.
const Short = 50 * time.Millisecond

// Interruptible lets the programs the test starts be interrupted also where the
// tests themselves run with SIGINT ignored, as in the background of a script:
// a shell that inherits that can neither be ended by it nor trap it.
func Interruptible(t *testing.T) {
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	t.Cleanup(func() { signal.Stop(c) })
}

// Together tries, side by side and before the test goes on, a script that leaves
// a program running that holds its output and one that leaves one that does not.
// Each prints that one's process id and ends with code.
func Together(t *testing.T, try func(t *testing.T, code int, body string)) {
	t.Run("leaves", func(t *testing.T) {
		for code, quiet := range map[int]string{0: "", 3: " >/dev/null 2>&1"} {
			t.Run(fmt.Sprintf("exit %d", code), func(t *testing.T) {
				t.Parallel()
				try(t, code, fmt.Sprintf("sleep 300%s & echo $!; exit %d", quiet, code))
			})
		}
	})
}

// Refusing is an output that takes nothing.
type Refusing struct{}

func (Refusing) Write([]byte) (int, error) { return 0, errors.New("full") }

// Script makes path a program that runs body with /bin/sh; called again for the same path
// it changes the body. macOS looks at each program file that is new when it is first
// started, for seconds at times: so path is a link to the one script of testdata, which is
// never written anew, and what it runs is read from path + ".body".
func Script(t testing.TB, path, body string) {
	t.Helper()
	if err := os.WriteFile(path+".body.part", []byte(body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".body.part", path+".body"); err != nil { // one that runs reads on in what it began with
		t.Fatal(err)
	}
	script := theScript(t)
	if to, err := os.Readlink(path); err == nil && to == script {
		return
	}
	_ = os.Remove(path)
	if err := os.Symlink(script, path); err != nil {
		t.Fatal(err)
	}
}

// theScript is the path of testdata/script, from the package that is tested.
func theScript(t testing.TB) string {
	t.Helper()
	at, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for dir := at; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(dir, "internal", "coretest", "progtest", "testdata", "script")
		}
		if dir == filepath.Dir(dir) {
			t.Fatalf("no go.mod above %s", at)
		}
	}
}
