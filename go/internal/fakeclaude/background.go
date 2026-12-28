package fakeclaude

import (
	"context"
	"crypto/sha1"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
)

// What claude --bg does here (measured 2026-12-27 and 2026-12-28, macOS 2.1.352
// and Linux 2.1.358, each once): it opens a session that a supervisor holds, with
// the message as its first turn, counted as the user's, and prints the session's
// short id, which is jobId in the record sessions/<pid>.json beside the whole
// sessionId, which begins with it. It ignores --session-id and says so. A
// --settings file and the caller's environment arrive in its hooks. With
// --name the title stays. `claude stop <id>` ends and archives the session.
// Archived in the app, its process went on and still took a line, its
// bridgeSessionId became empty and its debug log said code 4090.
//
// Not measured, so only the stand-in's own choice: the words it prints (the
// short id alone is measured); how it finds the session of an id for stop (by
// the short id or the start of the whole one); the record of an ended session
// (it stays); how a session ends that nobody stops (the stand-in's session
// ends once its folder is gone or after orphanLimit); the form of the id of the
// backend ("cse_" and what follows).

// bgFlagsWithValue are the options of claude that take a value, so that a message
// is told from one.
var bgFlagsWithValue = []string{"--name", "-n", "--model", "--settings", "--session-id", "--resume", "--permission-mode",
	"--plugin-dir", "--append-system-prompt", "--add-dir", "--mcp-config", "--debug-file", "--effort"}

// bgOpts is what a run of claude --bg is given.
type bgOpts struct {
	name, message, debug string
	remote               bool
	sessionID            bool
}

func parseBg(args []string) bgOpts {
	o := bgOpts{name: cmpFirst(flag(args, "--name"), flag(args, "-n")), debug: flag(args, "--debug-file"),
		remote: has(args, "--remote-control"), sessionID: flag(args, "--session-id") != ""}
	if n := len(args); n > 0 && !strings.HasPrefix(args[n-1], "-") && (n == 1 || !slices.Contains(bgFlagsWithValue, args[n-2])) {
		o.message = args[n-1]
	}
	return o
}

func cmpFirst(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// bgIDs gives a new session its short id, the id its hooks are given (which
// begins with the short id) and its id at the backend.
func bgIDs() (job, local, bridge string) {
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%d-%d", os.Getpid(), clock.Real().Now().UnixNano())
	job = fmt.Sprintf("%08x", h.Sum32())
	s := sha1.Sum([]byte(job))
	local = fmt.Sprintf("%s-%x-%x-%x-%x", job, s[0:2], s[2:4], s[4:6], s[6:12])
	return job, local, "cse_fake" + job
}

// background is claude --bg: it starts the session as a process of its own that
// outlives this one, waits until it is ready, and prints its short id.
func background(c Control, args []string) {
	begin(c, "background", args, "")
	o := parseBg(args)
	job, local, bridge := bgIDs()
	dir := filepath.Join(c.Background.Dir, "bg", job)
	if os.MkdirAll(dir, 0o700) != nil {
		fmt.Fprintln(os.Stderr, "fakeclaude: no folder for the session")
		os.Exit(1)
	}
	if o.message != "" {
		_ = os.WriteFile(filepath.Join(dir, "first-message"), []byte(o.message), 0o600)
	}
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	argv := []string{exe, sessionArg, dir, "--detached", "--job", job, "--local", local, "--session-id", "bg_" + local}
	if o.remote {
		argv = append(argv, "--bridge", bridge)
	}
	if o.name != "" {
		argv = append(argv, "--name", o.name)
	}
	if o.debug != "" {
		argv = append(argv, "--debug-file", o.debug)
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		os.Exit(1)
	}
	if _, err := os.StartProcess(exe, argv, &os.ProcAttr{Files: []*os.File{null, null, null}, Sys: &syscall.SysProcAttr{Setsid: true}}); err != nil {
		fmt.Fprintln(os.Stderr, "fakeclaude: the session did not start")
		os.Exit(1)
	}
	deadline := clock.Real().Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		if !clock.Real().Now().Before(deadline) {
			fmt.Fprintln(os.Stderr, "fakeclaude: the session was not ready")
			os.Exit(1)
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
	if o.sessionID {
		fmt.Println("--session-id is ignored with --bg")
	}
	fmt.Println(job)
}

// stopBackground is claude stop <id>: it ends the session of that id and
// archives it.
func stopBackground(c Control, args []string) {
	begin(c, "stop", args, "")
	if c.Background == nil || len(args) < 2 {
		fmt.Fprintln(os.Stderr, "fakeclaude: no session to stop")
		os.Exit(1)
	}
	names, _ := filepath.Glob(filepath.Join(c.Background.Dir, "bg", args[1]+"*"))
	if len(names) != 1 {
		fmt.Fprintln(os.Stderr, "fakeclaude: no session "+args[1])
		os.Exit(1)
	}
	_ = os.WriteFile(filepath.Join(names[0], "stop"), nil, 0o600)
	for i := 0; i < 500; i++ { // it is gone once its pid file says so
		b, _ := os.ReadFile(filepath.Join(names[0], "ready"))
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if pid == 0 || syscall.Kill(pid, 0) != nil {
			return
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
}

// archiveInApp is what the app's archiving does to a session that claude --bg
// opened: its process goes on, its record says no bridge session any more and
// its debug log has the code.
func (cv *session) archiveInApp() {
	cv.archived = true
	cv.bridge = ""
	cv.mu.Lock()
	defer cv.mu.Unlock()
	cv.status(cv.currentStatus())
	appendLines(cv.debugFile, "archived by the app: code 4090")
}

// currentStatus is the status the record has now.
func (cv *session) currentStatus() string {
	cv.lmu.Lock()
	defer cv.lmu.Unlock()
	if cv.busy {
		return "busy"
	}
	return "idle"
}
