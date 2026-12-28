package fakeclaude

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
)

// hookLogger writes a script that appends each hook call (its event and its
// input) to a log, and returns both.
func hookLogger(t *testing.T, status int) (script, log string) {
	t.Helper()
	dir := t.TempDir()
	script, log = filepath.Join(dir, "hook.sh"), filepath.Join(dir, "hooks.log")
	body := "#!/bin/sh\necho \"$1 $2 $(cat)\" >> " + log + "\nexit " + strconv.Itoa(status) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return script, log
}

// startService starts the stand-in as a service in cwd with its debug log in
// logs; stop kills what is left of its group.
func startService(t *testing.T, exe string, env []string, cwd, logs string, args ...string) (cmd *exec.Cmd, stop func()) {
	t.Helper()
	cmd = exec.Command(exe, append([]string{"remote-control", "--name", "box", "--debug-file", filepath.Join(logs, "debug.log")}, args...)...)
	cmd.Env, cmd.Dir = env, cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd, func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}
}

// A session runs its own SessionStart hook (source startup, a UUID as
// its id) when it starts; at a graceful stop the service sends it SIGTERM, it
// runs its SessionEnd hook (reason other) and exits 143, the service writes
// the session's end and exits 0, as a real service and session do.
//
//gate:slow it starts the stand-in as processes and waits for their hooks and ends; the time follows the host's load
func TestASessionRunsItsOwnHooksAndAGracefulStopEndsItWith143AndTheServiceWith0(t *testing.T) {
	dir, logs, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	script, log := hookLogger(t, 0)
	exe, env := Setup(t, Control{Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{script}, IDs: true, Hooks: true, Registered: everyHook}}})
	cmd, stop := startService(t, exe, env, cwd, logs)
	defer stop()
	id := strings.TrimSpace(string(waitFor(t, filepath.Join(dir, strconv.Itoa(cmd.Process.Pid), "session-id"))))
	started := waitForAll(t, log, "hook SessionStart", `"source":"startup"`)
	if strings.Contains(started, id) || !strings.Contains(started, `"session_id":"`+LocalID(id)+`"`) {
		t.Fatalf("the hook's id is not the session's UUID: %s", started)
	}
	waitForAll(t, filepath.Join(logs, "debug-"+id+".log"),
		"Hooks: SessionStart:startup [command hook 1] (plugin nestbox@inline) finished with status 0")

	_ = cmd.Process.Signal(syscall.SIGINT)
	err := cmd.Wait()
	if err != nil {
		t.Fatalf("the service did not exit 0: %v", err)
	}
	waitForAll(t, log, "hook SessionEnd", `"reason":"other"`)
	waitForAll(t, filepath.Join(logs, "debug-"+id+".log"), "SessionEnd:other [command hook] completed with status 0")
	waitForAll(t, filepath.Join(logs, "debug.log"), "SIGINT received", "interrupted signal=null exit_code=143",
		"workId="+id+" exited status=interrupted duration=", "Skipping archive+deregister")
}

// With the backend still holding the folder's last pre-created
// session, the next service takes it up again: the adoption line, the
// same id with --resume, and no new session.
func TestALaterServiceTakesUpTheEarlierSessionAgainWhenTheBackendHoldsIt(t *testing.T) {
	t.Parallel()
	dir, logs, cwd, records := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	exe, env := Setup(t, Control{RecordDir: records, Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{"/bin/sh", "-c", "cat"}, IDs: true, Readopt: true}}})
	cmd, stop := startService(t, exe, env, cwd, logs)
	first := strings.TrimSpace(string(waitFor(t, filepath.Join(dir, strconv.Itoa(cmd.Process.Pid), "session-id"))))
	stop()
	cmd, stop = startService(t, exe, env, cwd, logs)
	defer stop()
	second := strings.TrimSpace(string(waitFor(t, filepath.Join(dir, strconv.Itoa(cmd.Process.Pid), "session-id"))))
	if second != first {
		t.Fatalf("the later service's session is %s, want the earlier %s", second, first)
	}
	waitForAll(t, filepath.Join(logs, "debug.log"), "Adopted session "+first+" re-queued via bridge/reconnect")
	out, err := exec.Command("ps", "-A", "-o", "args=").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "--session-id "+first+" --resume") {
		t.Fatalf("no session process runs %s with --resume", first)
	}
}

// A session opened as from the app gets a new id; one beyond the
// service's capacity writes the real capacity line and opens once a place
// frees, here by an archive as from the app, which writes the real archive
// line, runs the SessionEnd hook and ends the session.
//
//gate:slow it starts the stand-in as processes and waits for an open, an archive and a freed place; the time follows the host's load
func TestAnOpenBeyondTheCapacityWaitsForAPlaceThatAnArchiveFrees(t *testing.T) {
	t.Parallel()
	dir, logs, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	script, log := hookLogger(t, 0)
	exe, env := Setup(t, Control{Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{script}, IDs: true, Hooks: true, Registered: everyHook, Capacity: 2}}})
	cmd, stop := startService(t, exe, env, cwd, logs)
	defer stop()
	mine := filepath.Join(dir, strconv.Itoa(cmd.Process.Pid))
	first := strings.TrimSpace(string(waitFor(t, filepath.Join(mine, "session-id"))))
	if err := os.WriteFile(filepath.Join(mine, "open.a"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	second := strings.TrimSpace(string(waitFor(t, filepath.Join(mine, "open.a.id"))))
	if second == first || !strings.HasPrefix(second, "cse_") {
		t.Fatalf("the opened session's id %q", second)
	}
	if err := os.WriteFile(filepath.Join(mine, "open.b"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, filepath.Join(logs, "debug.log"), "[bridge:work] At capacity (2/2), cannot spawn new session for workId=")
	if _, err := os.Stat(filepath.Join(mine, "open.b.id")); err == nil {
		t.Fatal("an open beyond the capacity was served")
	}
	if err := os.WriteFile(filepath.Join(mine, second, "archive"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitForAll(t, filepath.Join(logs, "debug-"+second+".log"), "[print.ts] end_session received, reason=archived")
	waitForAll(t, log, `"session_id":"`+LocalID(second)+`","source"`, "hook SessionEnd")
	waitFor(t, filepath.Join(mine, "open.b.id"))
}

// A service that reads the trust exits 1 with the real text when its folder
// is not trusted, and runs when it is.
func TestAServiceThatReadsTheTrustRefusesAnUntrustedFolder(t *testing.T) {
	t.Parallel()
	logs, cwd := t.TempDir(), t.TempDir()
	exe, env := Setup(t, Control{Service: Service{Register: true, Trust: true}})
	cmd := exec.Command(exe, "remote-control", "--name", "box", "--debug-file", filepath.Join(logs, "debug.log"))
	cmd.Env, cmd.Dir = env, cwd
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 ||
		!strings.Contains(string(out), "Error: Workspace not trusted. Please run `claude` in ") {
		t.Fatalf("an untrusted folder: %v %q", err, out)
	}
	if _, err := os.Stat(filepath.Join(logs, "debug.log")); err == nil {
		t.Fatal("the refused service wrote its debug log")
	}
	real, _ := filepath.EvalSymlinks(cwd)
	home := strings.TrimPrefix(env[1], "HOME=")
	doc := `{"projects":{"` + real + `":{"hasTrustDialogAccepted":true}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, stop := startService(t, exe, env, cwd, logs)
	defer stop()
	waitForAll(t, filepath.Join(logs, "debug.log"), "Registered, server environmentId=")
	_ = cmd
}

// A command asked to be slow answers only after its delay; a service asked to
// start slowly writes nothing until its delay has passed.
func TestDelaysHoldTheAnswerAndTheServicesFirstLine(t *testing.T) {
	t.Parallel()
	logs, cwd := t.TempDir(), t.TempDir()
	exe, env := Setup(t, Control{DelayMS: map[string]int{"auth": 200}, Service: Service{Register: true, StartDelayMS: 300}})
	t0 := clock.Real().Now()
	if out, err := runWith(exe, env, "auth", "status", "--json"); err != nil || !strings.Contains(out, "loggedIn") {
		t.Fatalf("auth status: %v %q", err, out)
	}
	if d := clock.Real().Now().Sub(t0); d < 200*time.Millisecond {
		t.Fatalf("auth status answered after %s", d)
	}
	_, stop := startService(t, exe, env, cwd, logs)
	defer stop()
	_ = clock.Sleep(context.Background(), clock.Real(), 150*time.Millisecond)
	if _, err := os.Stat(filepath.Join(logs, "debug.log")); err == nil {
		t.Fatal("the slow service wrote its debug log at once")
	}
	waitForAll(t, filepath.Join(logs, "debug.log"), "Registered")
}

func runWith(exe string, env []string, args ...string) (string, error) {
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	out, err := cmd.Output()
	return string(out), err
}

// startServiceOut is startService with the service's standard output in a
// file, whose path it returns too.
func startServiceOut(t *testing.T, exe string, env []string, cwd, logs string) (cmd *exec.Cmd, out string, stop func()) {
	t.Helper()
	out = filepath.Join(logs, "stdout")
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd = exec.Command(exe, "remote-control", "--name", "box", "--debug-file", filepath.Join(logs, "debug.log"))
	cmd.Env, cmd.Dir, cmd.Stdout = env, cwd, f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd, out, func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}
}

// exitOf waits for cmd to end and returns its exit code.
func exitOf(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0
	case <-clock.Real().NewTimer(10 * time.Second).C():
		t.Fatal("the service did not end")
	}
	return -1
}

// A request of a session with turns is one turn: its prompt's record in
// the transcript copy the service named in its debug log, UserPromptSubmit
// before the command, the result's record and Stop after the answer; an
// interrupted turn leaves its result's record and fires no Stop.
//
//gate:slow it starts the stand-in as processes and waits for their hooks; the time follows the host's load
func TestATurnWritesItsRecordsToTheTranscriptCopyAndRunsItsHooksAroundTheAnswer(t *testing.T) {
	t.Parallel()
	dir, logs, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	script, log := hookLogger(t, 0)
	exe, env := Setup(t, Control{Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{script}, IDs: true, Hooks: true, Registered: everyHook, Turns: true}}})
	cmd, stop := startService(t, exe, env, cwd, logs)
	defer stop()
	mine := filepath.Join(dir, strconv.Itoa(cmd.Process.Pid))
	id := strings.TrimSpace(string(waitFor(t, filepath.Join(mine, "session-id"))))
	copyFile := filepath.Join(strings.TrimPrefix(env[1], "HOME="), ".claude", "child-logs", "bridge-transcript-"+id+".jsonl")
	waitForAll(t, filepath.Join(logs, "debug.log"), "[bridge:session] Transcript log: "+copyFile)
	waitForAll(t, log, "hook SessionStart")
	if err := writeRequest(filepath.Join(mine, "ask.in"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, filepath.Join(mine, "ask.out"))
	hooks := waitForAll(t, log, "hook UserPromptSubmit", `"prompt":"ask"`, "hook Stop")
	if strings.Index(hooks, "hook UserPromptSubmit") > strings.Index(hooks, "hook Stop") {
		t.Fatalf("Stop came before UserPromptSubmit: %s", hooks)
	}
	records := waitForAll(t, copyFile, `"subtype":"hook_response"`, `"type":"user"`, `"type":"result"`)
	if strings.Index(records, `"type":"user"`) > strings.Index(records, `"type":"result"`) {
		t.Fatalf("the result's record came before the prompt's: %s", records)
	}
	if err := writeRequest(filepath.Join(mine, "interrupted.cut.in"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, filepath.Join(mine, "interrupted.cut.out"))
	waitForAll(t, copyFile, `"subtype":"error_during_execution"`)
	if b, _ := os.ReadFile(log); strings.Count(string(b), "hook Stop") != 1 {
		t.Fatalf("an interrupted turn fired Stop: %s", b)
	}
}

// A session with heartbeats writes the heartbeat line to its debug log, and
// the failure line instead while its service is steered offline; the service
// prints its Reconnecting line while offline and the Reconnected line once
// back, and gives up with its two lines and exit 1 when offline long enough.
//
//gate:slow it starts the stand-in as processes and steers it offline and back; the time follows the host's load
func TestANetworkLossShowsInTheStatusLinesAndHeartbeatsAndEndsInAGiveUp(t *testing.T) {
	t.Parallel()
	dir, logs, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	c := Control{Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{"/bin/sh", "-c", "cat"}, IDs: true, HeartbeatMS: 100}}}
	exe, env := Setup(t, c)
	ctl := strings.TrimPrefix(env[4], EnvControl+"=")
	cmd, out, stop := startServiceOut(t, exe, env, cwd, logs)
	defer stop()
	id := strings.TrimSpace(string(waitFor(t, filepath.Join(dir, strconv.Itoa(cmd.Process.Pid), "session-id"))))
	session := filepath.Join(logs, "debug-"+id+".log")
	waitForAll(t, session, "CCRClient: Heartbeat sent")
	c.Service.Offline = true
	Write(t, ctl, c)
	waitForAll(t, out, "Reconnecting · retrying in ")
	waitForAll(t, session, "CCRClient: Heartbeat failed")
	c.Service.Offline = false
	Write(t, ctl, c)
	waitForAll(t, out, "] Reconnected after ")
	c.Service.Offline, c.Service.GiveUpAfterMS = true, 500
	Write(t, ctl, c)
	if code := exitOf(t, cmd); code != 1 {
		t.Fatalf("the service gave up with %d, want 1", code)
	}
	waitForAll(t, out, "Error: Server unreachable for 0 minutes, giving up.", "Environment preserved.")
}

// With the pointer, a service registers again as the environment it was
// after a normal stop, writing the reuse line; a start without the network
// exits 69 and leaves the pointer; the give-up that drops the environment
// prints its two lines, removes the pointer and exits 4, and the next start
// is a new environment.
//
//gate:slow it starts the stand-in as processes and steers them offline; the time follows the host's load
func TestThePointerKeepsTheEnvironmentAcrossAStopAndTheDroppingGiveUpLosesIt(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	c := Control{Service: Service{Register: true, Pointer: true}}
	exe, env := Setup(t, c)
	ctl := strings.TrimPrefix(env[4], EnvControl+"=")
	registeredAs := func(debugLog string) string {
		t.Helper()
		waitForAll(t, debugLog, "Registered, server environmentId=")
		b, _ := os.ReadFile(debugLog)
		_, id, _ := strings.Cut(string(b), "Registered, server environmentId=")
		return strings.TrimSpace(strings.SplitN(id, "\n", 2)[0])
	}

	logs := t.TempDir()
	cmd, _, stop := startServiceOut(t, exe, env, cwd, logs)
	defer stop()
	first := registeredAs(filepath.Join(logs, "debug.log"))
	_ = cmd.Process.Signal(syscall.SIGINT)
	if code := exitOf(t, cmd); code != 0 {
		t.Fatalf("a normal stop ended with %d", code)
	}

	c.Service.Offline = true
	Write(t, ctl, c)
	logs = t.TempDir()
	cmd, out, stop2 := startServiceOut(t, exe, env, cwd, logs)
	defer stop2()
	if code := exitOf(t, cmd); code != 69 {
		t.Fatalf("a start without the network ended with %d, want 69", code)
	}
	waitForAll(t, out, "Error: getaddrinfo ENOTFOUND api.anthropic.com")

	c.Service.Offline = false
	Write(t, ctl, c)
	logs = t.TempDir()
	cmd, _, stop3 := startServiceOut(t, exe, env, cwd, logs)
	defer stop3()
	if again := registeredAs(filepath.Join(logs, "debug.log")); again != first {
		t.Fatalf("registered as %s after a normal stop, want %s", again, first)
	}
	waitForAll(t, filepath.Join(logs, "debug.log"), "Found prior environment "+first+" in pointer")
	c.Service.Offline, c.Service.GiveUpAfterMS, c.Service.GiveUpDrops = true, 500, true
	Write(t, ctl, c)
	if code := exitOf(t, cmd); code != 4 {
		t.Fatalf("the dropping give-up ended with %d, want 4", code)
	}
	waitForAll(t, filepath.Join(logs, "debug.log"), "DELETE /v1/environments/bridge/"+first, "[bridge:pointer] cleared ")

	c.Service.Offline, c.Service.GiveUpAfterMS, c.Service.GiveUpDrops = false, 0, false
	Write(t, ctl, c)
	logs = t.TempDir()
	_, _, stop4 := startServiceOut(t, exe, env, cwd, logs)
	defer stop4()
	if next := registeredAs(filepath.Join(logs, "debug.log")); next == first {
		t.Fatalf("registered as %s again after the give-up dropped it", next)
	}
}

// A service whose own sign-in is refused writes the 401 line and exits 1,
// running or at its start; from 2.1.340 a service stops with its text when
// auth status names another account than at its start, and before it does
// not.
//
//gate:slow it starts the stand-in as processes and steers them; the time follows the host's load
func TestARefusedSignInAndAnotherAccountStopTheService(t *testing.T) {
	t.Parallel()
	logs, cwd := t.TempDir(), t.TempDir()
	c := Control{Auth: map[string]any{"loggedIn": true, "email": "a@example.com"}, Service: Service{Register: true}}
	exe, env := Setup(t, c)
	ctl := strings.TrimPrefix(env[4], EnvControl+"=")
	cmd, out, stop := startServiceOut(t, exe, env, cwd, logs)
	defer stop()
	waitForAll(t, filepath.Join(logs, "debug.log"), "Registered")
	c.Auth["email"] = "b@example.com"
	Write(t, ctl, c)
	if code := exitOf(t, cmd); code != 1 {
		t.Fatalf("the service stopped with %d at another account, want 1", code)
	}
	waitForAll(t, out, "signed-in claude.ai account or organization changed on this machine")

	c.Version = "2.1.339"
	Write(t, ctl, c)
	cmd, _, stop2 := startServiceOut(t, exe, env, cwd, t.TempDir())
	defer stop2()
	_ = clock.Sleep(context.Background(), clock.Real(), 300*time.Millisecond)
	c.Auth["email"] = "a@example.com"
	Write(t, ctl, c)
	_ = clock.Sleep(context.Background(), clock.Real(), 3*watchEvery)
	if syscall.Kill(cmd.Process.Pid, 0) != nil {
		t.Fatal("a service of 2.1.339 stopped at another account")
	}

	c.Service.AuthFailed = true
	Write(t, ctl, c)
	if code := exitOf(t, cmd); code != 1 {
		t.Fatalf("a running service with its sign-in refused ended with %d, want 1", code)
	}
	logs2 := t.TempDir()
	cmd, _, stop3 := startServiceOut(t, exe, env, cwd, logs2)
	defer stop3()
	if code := exitOf(t, cmd); code != 1 {
		t.Fatalf("a service started with its sign-in refused ended with %d, want 1", code)
	}
	got := waitForAll(t, filepath.Join(logs2, "debug.log"), "Poll: Authentication failed (401)")
	if strings.Contains(got, "Registered") {
		t.Fatalf("a service whose sign-in is refused registered: %s", got)
	}
}

// A session of a service killed alone keeps running, as a real one does;
// it ends once its folder is gone. Without Outlive it ends with its
// service.
//
//gate:slow it starts the stand-in as processes and waits for a session to outlive its service; the time follows the host's load
func TestASessionOutlivesAServiceKilledAloneUntilItsFolderIsGone(t *testing.T) {
	t.Parallel()
	dir, logs, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	exe, env := Setup(t, Control{Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{"/bin/sh", "-c", "echo $PPID"}, Outlive: true}}})
	cmd, stop := startService(t, exe, env, cwd, logs)
	defer stop()
	mine := filepath.Join(dir, strconv.Itoa(cmd.Process.Pid))
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(mine); err == nil {
			break
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 10*time.Millisecond)
	}
	if err := writeRequest(filepath.Join(mine, "a.in"), nil); err != nil {
		t.Fatal(err)
	}
	session, err := strconv.Atoi(strings.TrimSpace(string(waitFor(t, filepath.Join(mine, "a.out")))))
	if err != nil || session == 0 {
		t.Fatalf("the session's pid: %v", err)
	}
	defer syscall.Kill(session, syscall.SIGKILL)
	_ = syscall.Kill(cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Wait()
	if err := writeRequest(filepath.Join(mine, "b.in"), nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, filepath.Join(mine, "b.out"))
	if syscall.Kill(session, 0) != nil {
		t.Fatal("the session ended with its service")
	}
	if err := os.RemoveAll(mine); err != nil {
		t.Fatal(err)
	}
	deadline := clock.Real().Now().Add(5 * time.Second)
	for syscall.Kill(session, 0) == nil {
		if !clock.Real().Now().Before(deadline) {
			t.Fatalf("the session %d still runs after its folder is gone", session)
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
}

// The stand-in reports the version in use when it was last compared with
// the real program.
func TestTheStandInReportsTheCurrentVersionByDefault(t *testing.T) {
	t.Parallel()
	exe, env := Setup(t, Control{})
	out, err := runWith(exe, env, "--version")
	if err != nil || out != DefaultVersion+" (Claude Code)\n" {
		t.Fatalf("--version: %v %q", err, out)
	}
}

// A session that keeps Claude Code's own transcript names it in each hook,
// writes a hook's title to it, writes the newest title again at each turn,
// and takes a rename as the app's rename does.
//
//gate:slow it starts the stand-in as processes and waits for their hooks; the time follows the host's load
func TestATitleFromAHookAndALaterRenameAreWrittenToTheSessionsTranscript(t *testing.T) {
	t.Parallel()
	dir, logs, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	hooks := filepath.Join(t.TempDir(), "hooks.log")
	script := filepath.Join(t.TempDir(), "hook.sh")
	body := "#!/bin/sh\necho \"$1 $2 $(cat)\" >> " + hooks + "\n" +
		"[ \"$2\" = SessionStart ] && echo '{\"hookSpecificOutput\":{\"hookEventName\":\"SessionStart\",\"sessionTitle\":\"web/1\"}}'\n" +
		"exit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	exe, env := Setup(t, Control{Service: Service{Register: true, Session: &Session{
		Dir: dir, Command: []string{script}, IDs: true, Hooks: true, Registered: everyHook, Turns: true, Transcript: true}}})
	cmd, stop := startService(t, exe, env, cwd, logs)
	defer stop()
	mine := filepath.Join(dir, strconv.Itoa(cmd.Process.Pid))
	id := strings.TrimSpace(string(waitFor(t, filepath.Join(mine, "session-id"))))
	started := waitForAll(t, hooks, "hook SessionStart")
	var transcript string
	for _, f := range strings.Split(started, `"transcript_path":"`)[1:] {
		transcript, _, _ = strings.Cut(f, `"`)
	}
	if filepath.Base(transcript) != LocalID(id)+".jsonl" {
		t.Fatalf("the hook named no transcript of the session: %s", started)
	}
	waitForAll(t, transcript, `"customTitle":"web/1"`, `"agentName":"web/1"`)
	// A request seen before its text is there is not taken for a rename to
	// nothing: requests are looked at by name, so the turn comes after it.
	rename := filepath.Join(mine, "rename.a.in")
	if err := os.WriteFile(rename, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeRequest(filepath.Join(mine, "turn.in"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, filepath.Join(mine, "turn.out"))
	if _, err := os.Stat(filepath.Join(mine, "rename.a.out")); err == nil {
		t.Fatal("a rename without its text was taken")
	}
	// The turn's last records come after its answer; the end of the next one is
	// told by a Stop of its own.
	waitForAll(t, hooks, "hook Stop")
	if err := os.Truncate(hooks, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rename, []byte("my name\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, filepath.Join(mine, "rename.a.out"))
	if err := writeRequest(filepath.Join(mine, "ask.in"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, filepath.Join(mine, "ask.out"))
	waitForAll(t, hooks, "hook Stop")
	b, _ := os.ReadFile(transcript)
	got := string(b)
	if n := strings.Count(got, `"customTitle":"my name"`); n < 3 || strings.LastIndex(got, `"customTitle":"web/1"`) > strings.LastIndex(got, `"customTitle":"my name"`) {
		t.Fatalf("the rename is not the newest title, written again at the turn (%d times):\n%s", n, got)
	}
}
