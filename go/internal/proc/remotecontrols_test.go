package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// startAs starts a shell under the name claude that runs the script word of its
// folder and waits, so that its command line is "claude <word>".
func startAs(t *testing.T, dir, word string) int {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, word), []byte("read -r line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := &exec.Cmd{Path: "/bin/sh", Args: []string{"claude", word}, Dir: dir}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

func TestTheServersOfRemoteControlAreFoundAmongTheHostsProcesses(t *testing.T) {
	dir := t.TempDir()
	server, other, message := startAs(t, dir, "remote-control"), startAs(t, dir, "rc"), startAs(t, dir, "hello")
	pids := func(skip func(Info) bool) []int {
		t.Helper()
		list, err := RemoteControls(System(), skip)
		if err != nil {
			t.Fatal(err)
		}
		var out []int
		for _, i := range list {
			out = append(out, i.PID)
			if i.PID == server && (i.PPID != os.Getpid() || i.Start.IsZero() || !slices.Equal(i.Args, []string{"claude", "remote-control"})) {
				t.Errorf("%+v", i)
			}
		}
		return out
	}
	// The command line of a program that has just begun cannot be read for a moment.
	got := pids(func(Info) bool { return false })
	for range 200 {
		if slices.Contains(got, server) && slices.Contains(got, other) {
			break
		}
		pause(10 * time.Millisecond)
		got = pids(func(Info) bool { return false })
	}
	if !slices.Contains(got, server) || !slices.Contains(got, other) || slices.Contains(got, message) {
		t.Errorf("found %v, of %d and %d and not %d", got, server, other, message)
	}
	if cwd, err := Cwd(server); err != nil || realPath(t, cwd) != realPath(t, dir) {
		t.Errorf("its folder is %q, %v", cwd, err)
	}
	if got := pids(func(i Info) bool { return i.PPID == os.Getpid() }); slices.Contains(got, server) || slices.Contains(got, other) {
		t.Errorf("left out by their parent and found: %v", got)
	}
}
