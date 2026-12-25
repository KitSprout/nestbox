package fakeclaude

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"nestbox/internal/clock"
)

// Service shapes remote-control run as a service (any arguments but --help).
//
// As a real service it ends gracefully on SIGINT: it sends SIGTERM to each of
// its sessions, writes their ends to its debug log, and exits 0.
type Service struct {
	// Print is printed first, as a service prints a cause it stops for.
	Print string `json:"print,omitempty"`
	// Register: it prints its connected status line, with the --name it was
	// given, and writes the registered line to its --debug-file.
	Register bool `json:"register,omitempty"`
	// Unregistered: it writes a first line to its --debug-file, so its
	// text can be read, and never registers.
	Unregistered bool `json:"unregistered,omitempty"`
	// EnvID is the environment id it registers as; default env_fake.
	EnvID string `json:"env_id,omitempty"`
	// Pointer: as a real service, it keeps the environment it registered as
	// in bridge-pointer.json, in the config folder's projects/<the working
	// folder's real path, each character not a letter or digit a dash>. A
	// start that finds the file registers again as that environment and
	// writes the reuse line; one that finds none registers as a new
	// environment, env_fake<pid> (EnvID is not used). A normal stop keeps
	// the file. A start while Offline cannot register: it prints the
	// resolver's error and exits 69, leaving the file as it is.
	Pointer bool `json:"pointer,omitempty"`
	// ExitAfterMS: it exits with ExitCode this many milliseconds after it
	// started; 0 runs until it is stopped.
	ExitAfterMS int `json:"exit_after_ms,omitempty"`
	ExitCode    int `json:"exit_code,omitempty"`
	// Trust: as a real service, it reads the trust of its working folder in
	// Claude Code's global file when it starts, and without it prints the
	// real refusal and exits 1, writing nothing to its debug log. The key is
	// the folder's real path or that of the git repository root holding it.
	Trust bool `json:"trust,omitempty"`
	// StartDelayMS: it stays silent this long after it started, writing and
	// printing nothing, as a real service on a loaded host did for 9 s.
	StartDelayMS int `json:"start_delay_ms,omitempty"`
	// Session: the service starts a session, a child process of
	// its own, that runs a command for each request a test hands it.
	Session *Session `json:"session,omitempty"`

	// The keys below are read again while the service runs (every
	// watchEvery), so a test steers a running service by rewriting the
	// control file.

	// Offline: the network is gone. The service prints its Reconnecting
	// status line again and again, and its sessions write a failed
	// heartbeat instead of a sent one; once it is back the service prints
	// the Reconnected line. Offline for GiveUpAfterMS (0: never), it prints
	// the gave-up lines and exits 1.
	Offline       bool `json:"offline,omitempty"`
	GiveUpAfterMS int  `json:"give_up_after_ms,omitempty"`
	// GiveUpDrops: the give-up is the other one Claude Code 2.1.345 has
	// (2026-12-18), which drops the environment: it prints the
	// persistent-errors line and the shutdown line, writes the
	// deregistration and the cleared pointer to its debug log, removes the
	// pointer (see Pointer) and exits 4.
	GiveUpDrops bool `json:"give_up_drops,omitempty"`
	// AuthFailed: the service's own sign-in to the backend is refused; it
	// writes the 401 line to its debug log and exits 1, at once when it
	// starts while this holds.
	AuthFailed bool `json:"auth_failed,omitempty"`
}

// Session is a session child of a service, as Claude Code starts one
// to run a tool: a process of the stand-in whose children are the tool
// processes, so the program under test sees a tool process under a
// session under a service. A test hands it a request by writing a file
// <Dir>/<service pid>/<name>.in, whose content is the standard input of one
// run of Command; the run's standard output is written to <name>.out in the
// same folder (whole, aside and renamed).
//
// More sessions are opened as from the app by writing a file
// <Dir>/<service pid>/open.<name>: the service starts one with a new id and
// writes the id to open.<name>.id; that session's folder, for its
// requests, is <Dir>/<service pid>/<id>. A file named archive in a
// session's folder archives it as from the app.
type Session struct {
	// Dir holds one folder per service, named by the service's process id.
	Dir string `json:"dir"`
	// Command is the program and its arguments; Env is added to the
	// service's environment for it.
	Command []string `json:"command"`
	Env     []string `json:"env,omitempty"`
	// IDs: the session is the service's pre-created one, with a
	// backend id of its own (--session-id on its command line, and in
	// <Dir>/<service pid>/session-id). The ids are kept per working folder,
	// as the backend keeps a computer's sessions.
	IDs bool `json:"ids,omitempty"`
	// RefuseEarlier: a service resumes the sessions of the earlier
	// services of its folder, ResumeAfterMS after it started, and the
	// backend refuses each as archived: as a real service, it writes the
	// session process's exit to its own debug log, and the
	// session's debug log beside it (debug-<id>.log) gets the refusal.
	// The process lives too briefly to be seen. A refused session is
	// not resumed again.
	RefuseEarlier bool `json:"refuse_earlier,omitempty"`
	ResumeAfterMS int  `json:"resume_after_ms,omitempty"`
	// Readopt: the backend still holds the folder's last pre-created
	// session, so a later service takes it up again: it writes the real
	// adoption line, starts that session with its id and --resume, and
	// creates no new one. Without it (and with IDs) every service creates a
	// new pre-created session.
	Readopt bool `json:"readopt,omitempty"`
	// Hooks: each session runs its own SessionStart hook (source
	// startup) when it starts, and its SessionEnd hook (reason other) when
	// it ends on SIGTERM, then exits 143, or is archived, then exits 0; it
	// writes the end of each to its debug log in Claude Code's two forms.
	Hooks bool `json:"hooks,omitempty"`
	// Capacity is the most sessions the service runs at once; 0 is no
	// limit. An open beyond it writes the real "At capacity" line and waits
	// for a place.
	Capacity int `json:"capacity,omitempty"`
	// Turns: each request not named hook.* is one turn, as a message from
	// the app is (see session.request); a session with an id then has a
	// transcript copy under the home's .claude/child-logs, which the service
	// names in its debug log as it starts the session.
	Turns bool `json:"turns,omitempty"`
	// HeartbeatMS: a session with an id writes its heartbeat line to its
	// debug log this often (a real one about every 20 s).
	HeartbeatMS int `json:"heartbeat_ms,omitempty"`
	// Outlive: a session whose service was killed alone (SIGKILL to the
	// service, not its group) keeps running, adopted by nobody, as a real
	// one does; it still ends once its folder is gone or after orphanLimit.
	Outlive bool `json:"outlive,omitempty"`
	// Transcript: a session with an id keeps Claude Code's own transcript
	// (projects/<the working folder's name>/<its hooks' id>.jsonl under the
	// config folder) and names it in each hook's transcript_path. A title a
	// hook's answer gives is written to it as a custom-title record, and the
	// newest title again at each user record and each turn's end, as the
	// real one does. A request named rename.<name>.in renames the session
	// to the request's text, as a rename in the app does.
	Transcript bool `json:"transcript,omitempty"`
	// Lines: a session with an id keeps the record of itself that Claude Code
	// keeps (sessions/<pid>.json under the config folder: its hooks' id, its
	// status and its socket) and takes a line written to the socket as a prompt
	// (session.line).
	Lines bool `json:"lines,omitempty"`
}

// Lines a real service and session write (as Claude Code 2.1.345 wrote
// them; the capacity and archive lines as earlier versions did).
const (
	lineRefused         = "[ERROR] CCRClient: Epoch mismatch (409, reason=session_not_active), shutting down"
	lineExitStatus      = "[DEBUG] [bridge:session] sessionId=[REDACTED] workId=%s exited status=%s duration=%s"
	lineExitError       = "[ERROR] Bridge session failed: Process exited with error"
	lineAdopted         = "[DEBUG] [bridge:init] Adopted session %s re-queued via bridge/reconnect"
	lineAtCapacity      = "[DEBUG] [bridge:work] At capacity (%d/%d), cannot spawn new session for workId=%s"
	lineShutdown        = "[DEBUG] [bridge:shutdown] SIGINT received, shutting down"
	lineInterrupted     = "[DEBUG] [bridge:session] sessionId=[REDACTED] interrupted signal=null exit_code=%d pid=%d"
	lineSkipArchive     = "[DEBUG] [bridge:shutdown] Skipping archive+deregister to allow resume (env %s, spawnMode same-dir)"
	lineArchived        = "[DEBUG] [print.ts] end_session received, reason=archived"
	lineHookFirstForm   = "[DEBUG] Hooks: %s [command hook 1] (plugin nestbox@inline) finished with status %d (%dms)"
	lineHookSecondForm  = "[DEBUG] %s [command hook 1] completed with status %d"
	textUntrusted       = "Error: Workspace not trusted. Please run `claude` in %s first to review and accept the workspace trust dialog."
	lineTranscriptLog   = "[DEBUG] [bridge:session] Transcript log: %s"
	lineHeartbeat       = "[DEBUG] CCRClient: Heartbeat sent"
	lineHeartbeatFailed = "[ERROR] CCRClient: Heartbeat failed"
	lineAuthFailed      = "[ERROR] Poll: Authentication failed (401)"
	// The status lines a service prints while the network is gone, and
	// when it is back or gives up (captured 2.1.323 to 2.1.328).
	textReconnecting = "·|· Reconnecting · retrying in 2.3s · disconnected %s"
	textReconnected  = "[%s] Reconnected after %ds"
	textGaveUp       = "[%s] Error: Server unreachable for %d minutes, giving up.\nEnvironment preserved. Restart `claude remote-control` to reconnect existing sessions."
	// The give-up that drops the environment, and what a start without the
	// network prints before it exits 69 (2.1.345, 2026-12-18).
	textGaveUpDrops  = "[%s] Error: Persistent errors for %d minutes, giving up.\n[%s] Shutting down %d active session…"
	textNoNetwork    = "Error: getaddrinfo ENOTFOUND api.anthropic.com"
	lineDeregister   = "[DEBUG] [bridge:api] DELETE /v1/environments/bridge/%s"
	linePointerClear = "[DEBUG] [bridge:pointer] cleared %s"
	linePointerReuse = "[DEBUG] [bridge:init] Found prior environment %s in pointer (ageMs=%d); requesting reuse on registration"
	// textAccountChanged holds the phrase of a service stopped by an account
	// change (2.1.340), in Claude Code's own words as its changelog and
	// errors page give them ("on this machine" is Claude Code's wording,
	// not nestbox's); the words around it are not known.
	textAccountChanged = "Error: The signed-in claude.ai account or organization changed on this machine."
)

// sessionIDs is the file of the sessions of the services of one
// working folder.
func sessionIDs(c Session, cwd string) string {
	h := fnv.New64a()
	h.Write([]byte(cwd))
	return filepath.Join(c.Dir, fmt.Sprintf("sessions-%x", h.Sum64()))
}

// newID is a backend session id.
func newID() string {
	return fmt.Sprintf("cse_fake%d_%d", os.Getpid(), clock.Real().Now().UnixNano())
}

// preCreated gives the service's pre-created session its id and returns
// the earlier services' sessions to resume; adopted tells that the id is
// the folder's last one, taken up again.
func preCreated(c Session) (id string, earlier []string, adopted bool) {
	cwd, _ := os.Getwd()
	path := sessionIDs(c, cwd)
	if b, err := os.ReadFile(path); err == nil {
		earlier = strings.Fields(string(b))
	}
	if c.Readopt && len(earlier) > 0 {
		return earlier[len(earlier)-1], nil, true
	}
	id = newID()
	keep := []string{id}
	if !c.RefuseEarlier {
		keep = append(earlier, id)
	}
	_ = os.MkdirAll(c.Dir, 0o700)
	_ = os.WriteFile(path, []byte(strings.Join(keep, "\n")+"\n"), 0o600)
	return id, earlier, false
}

// refuse writes what a service and the sessions it resumed write when
// the backend refuses them.
func refuse(debugFile string, ids []string, after time.Duration) {
	_ = clock.Sleep(context.Background(), clock.Real(), after)
	for _, id := range ids {
		appendLines(filepath.Join(filepath.Dir(debugFile), "debug-"+id+".log"), lineRefused)
		appendLines(debugFile, fmt.Sprintf(lineExitStatus, id, "failed", "1s"), lineExitError)
	}
}

// appendLines appends lines stamped now, as Claude Code's debug logs are.
func appendLines(path string, lines ...string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	for _, l := range lines {
		_, _ = f.WriteString(clock.Real().Now().UTC().Format("2006-01-02T15:04:05.000Z") + " " + l + "\n")
	}
}

// sessionArg is the argument the service starts its session with;
// the folder to watch follows.
const sessionArg = "__fakeclaude_session"

// running is one session process of the service.
type running struct {
	id    string
	pid   int
	start time.Time
	done  chan int // its exit code, once it ended
}

// service is a running stand-in service.
type service struct {
	session   *Session
	debugFile string
	envID     string
	pointer   string // the pointer file, "" without Pointer
	dir       string // <Dir>/<pid>, "" without sessions

	mu       sync.Mutex
	sessions []*running
}

// startSession starts a session child of the service in its folder
// dir; id, when given, is its backend id, and resume says it is taken
// up again.
func (s *service) startSession(dir, id string, resume bool) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	argv := []string{exe, sessionArg, dir, "--parent", strconv.Itoa(os.Getpid())}
	if id != "" {
		argv = append(argv, "--session-id", id)
		if resume {
			argv = append(argv, "--resume")
		}
		if s.debugFile != "" {
			argv = append(argv, "--debug-file", filepath.Join(filepath.Dir(s.debugFile), "debug-"+id+".log"))
		}
		if s.session.Turns {
			appendLines(s.debugFile, fmt.Sprintf(lineTranscriptLog, copyPath(id)))
		}
	}
	p, err := os.StartProcess(exe, argv, &os.ProcAttr{Files: []*os.File{nil, os.Stdout, os.Stderr}})
	if err != nil {
		return
	}
	// The id is told once the session runs: a test that reads it and kills
	// the service's group then ends the session too.
	if id != "" && os.WriteFile(filepath.Join(dir, "session-id.tmp"), []byte(id+"\n"), 0o600) == nil {
		_ = os.Rename(filepath.Join(dir, "session-id.tmp"), filepath.Join(dir, "session-id"))
	}
	r := &running{id: id, pid: p.Pid, start: clock.Real().Now(), done: make(chan int, 1)}
	s.mu.Lock()
	s.sessions = append(s.sessions, r)
	s.mu.Unlock()
	go func() {
		st, _ := p.Wait()
		code := -1
		if st != nil {
			code = st.ExitCode()
		}
		s.mu.Lock()
		for i, x := range s.sessions {
			if x == r {
				s.sessions = append(s.sessions[:i], s.sessions[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
		r.done <- code
	}()
}

// live is the number of the service's sessions running.
func (s *service) live() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

// opens serves the opens a test asks for, oldest name first: each starts a
// new session while the service has room; one beyond its capacity
// writes the capacity line once and waits for a place.
func (s *service) opens() {
	told := map[string]bool{}
	ids := map[string]string{}
	for {
		names, _ := filepath.Glob(filepath.Join(s.dir, "open.*"))
		sort.Strings(names)
		for _, n := range names {
			if strings.HasSuffix(n, ".id") || strings.HasSuffix(n, ".tmp") {
				continue
			}
			if _, err := os.Stat(n + ".id"); err == nil {
				continue
			}
			if ids[n] == "" {
				ids[n] = newID()
			}
			id := ids[n]
			if c := s.session.Capacity; c > 0 && s.live() >= c {
				if !told[n] {
					told[n] = true
					appendLines(s.debugFile, fmt.Sprintf(lineAtCapacity, c, c, id))
				}
				continue
			}
			s.startSession(filepath.Join(s.dir, id), id, false)
			if os.WriteFile(n+".id.tmp", []byte(id+"\n"), 0o600) == nil {
				_ = os.Rename(n+".id.tmp", n+".id")
			}
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 50*time.Millisecond)
	}
}

// stop is the graceful stop on SIGINT: each session gets SIGTERM and
// its end is written as a real service writes it; then the service exits 0.
func (s *service) stop() {
	appendLines(s.debugFile, lineShutdown)
	s.endSessions()
	appendLines(s.debugFile, fmt.Sprintf(lineSkipArchive, s.envID))
	os.Exit(0)
}

// giveUpDrops is the give-up that drops the environment: the sessions end,
// the environment is deregistered and the pointer removed; exit 4.
func (s *service) giveUpDrops(gone time.Duration) {
	now := clock.Real().Now().Format("15:04:05")
	fmt.Printf(textGaveUpDrops+"\n", now, int(gone.Minutes()), now, s.live())
	s.endSessions()
	appendLines(s.debugFile, fmt.Sprintf(lineDeregister, s.envID))
	if s.pointer != "" {
		_ = os.Remove(s.pointer)
		appendLines(s.debugFile, fmt.Sprintf(linePointerClear, s.pointer))
	}
	os.Exit(4)
}

// endSessions sends each session SIGTERM and writes its end as a real
// service writes it.
func (s *service) endSessions() {
	s.mu.Lock()
	sessions := append([]*running(nil), s.sessions...)
	s.mu.Unlock()
	for _, r := range sessions {
		_ = syscall.Kill(r.pid, syscall.SIGTERM)
	}
	limit := clock.Real().NewTimer(10 * time.Second)
	defer limit.Stop()
	for _, r := range sessions {
		select {
		case code := <-r.done:
			if r.id != "" {
				appendLines(s.debugFile, fmt.Sprintf(lineInterrupted, code, r.pid),
					fmt.Sprintf(lineExitStatus, r.id, "interrupted", duration(clock.Real().Now().Sub(r.start))))
			}
		case <-limit.C():
		}
	}
}

// duration writes a duration as a real service does: "2s", "1m 27s", "6h 28m
// 37s".
func duration(d time.Duration) string {
	d = d.Round(time.Second)
	h, m, sec := int(d/time.Hour), int(d%time.Hour/time.Minute), int(d%time.Minute/time.Second)
	switch {
	case h > 0:
		return fmt.Sprintf("%dh %dm %ds", h, m, sec)
	case m > 0:
		return fmt.Sprintf("%dm %ds", m, sec)
	}
	return fmt.Sprintf("%ds", sec)
}

// trusted reads whether Claude Code's global file trusts the working folder:
// under its real path, or under the root of the git repository holding it.
func trusted() bool {
	file := filepath.Join(os.Getenv("HOME"), ".claude.json")
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		file = filepath.Join(d, ".claude.json")
	}
	var doc struct {
		Projects map[string]map[string]any `json:"projects"`
	}
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &doc) != nil {
		return false
	}
	wd, _ := os.Getwd()
	dir, err := filepath.EvalSymlinks(wd)
	if err != nil {
		return false
	}
	keys := []string{dir}
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			keys = append(keys, d)
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	for _, k := range keys {
		if doc.Projects[k]["hasTrustDialogAccepted"] == true {
			return true
		}
	}
	return false
}

// pointerFile is the service's pointer file: bridge-pointer.json in the
// working folder's project folder.
func pointerFile() string { return filepath.Join(projectDir(), "bridge-pointer.json") }

// projectDir is the working folder's project folder: the config folder's
// projects/<the working folder's real path, each character not a letter or
// digit a dash>.
func projectDir() string {
	config := filepath.Join(os.Getenv("HOME"), ".claude")
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		config = d
	}
	wd, _ := os.Getwd()
	if dir, err := filepath.EvalSymlinks(wd); err == nil {
		wd = dir
	}
	name := []byte(wd)
	for i, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			name[i] = '-'
		}
	}
	return filepath.Join(config, "projects", string(name))
}

// pointer is what the pointer file holds (a real one holds more).
type pointer struct {
	EnvironmentID string `json:"environmentId"`
}

// readPointer reads the environment id of a pointer file and its age.
func readPointer(path string) (string, time.Duration, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", 0, false
	}
	var p pointer
	if json.Unmarshal(b, &p) != nil || p.EnvironmentID == "" {
		return "", 0, false
	}
	var age time.Duration
	if st, err := os.Stat(path); err == nil {
		age = clock.Real().Now().Sub(st.ModTime())
	}
	return p.EnvironmentID, age, true
}

// writePointer writes the pointer file of the environment id.
func writePointer(path, id string) {
	b, _ := json.Marshal(pointer{EnvironmentID: id})
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil && os.WriteFile(path+".tmp", b, 0o600) == nil {
		_ = os.Rename(path+".tmp", path)
	}
}

// serve runs the stand-in as a Remote Control service.
func serve(c Control, args []string) {
	sc := c.Service
	stops := make(chan os.Signal, 1)
	signal.Notify(stops, syscall.SIGINT)
	if sc.StartDelayMS > 0 {
		_ = clock.Sleep(context.Background(), clock.Real(), time.Duration(sc.StartDelayMS)*time.Millisecond)
	}
	if sc.Trust && !trusted() {
		wd, _ := os.Getwd()
		fmt.Printf(textUntrusted+"\n", wd)
		os.Exit(1)
	}
	if sc.AuthFailed {
		appendLines(flag(args, "--debug-file"), lineAuthFailed)
		os.Exit(1)
	}
	s := &service{session: sc.Session, debugFile: flag(args, "--debug-file"), envID: sc.EnvID}
	if s.envID == "" {
		s.envID = "env_fake"
	}
	if sc.Pointer {
		if sc.Offline {
			fmt.Println(textNoNetwork)
			os.Exit(69)
		}
		s.pointer = pointerFile()
		if id, age, ok := readPointer(s.pointer); ok {
			appendLines(s.debugFile, fmt.Sprintf(linePointerReuse, id, age.Milliseconds()))
			s.envID = id
		} else {
			s.envID = "env_fake" + strconv.Itoa(os.Getpid())
		}
		writePointer(s.pointer, s.envID)
	}
	if sc.Print != "" {
		fmt.Println(sc.Print)
	}
	if sc.Register {
		appendLines(s.debugFile, "[DEBUG] [bridge:init] Registered, server environmentId="+s.envID)
		fmt.Printf("·✔︎· Connected · %s\n", flag(args, "--name"))
	}
	if sc.Unregistered {
		appendLines(s.debugFile, "[DEBUG] starting")
	}
	if cv := s.session; cv != nil {
		s.dir = filepath.Join(cv.Dir, strconv.Itoa(os.Getpid()))
		id, adopted := "", false
		var earlier []string
		if cv.IDs && !contains(args, noFirstSession) {
			id, earlier, adopted = preCreated(*cv)
			if adopted {
				appendLines(s.debugFile, fmt.Sprintf(lineAdopted, id))
			}
		}
		if !contains(args, noFirstSession) {
			s.startSession(s.dir, id, adopted)
		}
		if s.debugFile != "" && cv.RefuseEarlier && len(earlier) > 0 {
			go refuse(s.debugFile, earlier, time.Duration(cv.ResumeAfterMS)*time.Millisecond)
		}
		go s.opens()
	}
	go s.watch(c)
	if sc.ExitAfterMS > 0 {
		go func() {
			_ = clock.Sleep(context.Background(), clock.Real(), time.Duration(sc.ExitAfterMS)*time.Millisecond)
			os.Exit(sc.ExitCode)
		}()
	}
	<-stops
	s.stop()
}

// watchEvery is how often a running service reads its control file again.
const watchEvery = 200 * time.Millisecond

// accountStopsFrom is the first version whose service stops when the host
// signs in to another account.
const accountStopsFrom = "2.1.340"

// watch reads the control file again and again while the service runs and
// acts on the keys a running service follows: the network gone and back, its
// own sign-in refused, and, from accountStopsFrom, another account signed in
// (auth status's email other than at the start).
func (s *service) watch(started Control) {
	email := authEmail(started)
	var offline, told time.Time
	for {
		_ = clock.Sleep(context.Background(), clock.Real(), watchEvery)
		c := loadControl()
		sc, now := c.Service, clock.Real().Now()
		if sc.AuthFailed {
			appendLines(s.debugFile, lineAuthFailed)
			os.Exit(1)
		}
		if e := authEmail(c); email != "" && e != "" && e != email && !olderThan(started.Version, accountStopsFrom) {
			fmt.Println(textAccountChanged)
			os.Exit(1)
		}
		switch {
		case sc.Offline:
			if offline.IsZero() {
				offline = now
			}
			gone := now.Sub(offline)
			if sc.GiveUpAfterMS > 0 && gone >= time.Duration(sc.GiveUpAfterMS)*time.Millisecond {
				if sc.GiveUpDrops {
					s.giveUpDrops(gone)
				}
				fmt.Printf(textGaveUp+"\n", now.Format("15:04:05"), int(gone.Minutes()))
				os.Exit(1)
			}
			if now.Sub(told) >= time.Second {
				told = now
				fmt.Printf(textReconnecting+"\n", duration(gone))
			}
		case !offline.IsZero():
			fmt.Printf(textReconnected+"\n", now.Format("15:04:05"), max(1, int(now.Sub(offline).Round(time.Second).Seconds())))
			offline, told = time.Time{}, time.Time{}
		}
	}
}

// authEmail is the email auth status gives under c, "" when none.
func authEmail(c Control) string {
	e, _ := c.Auth["email"].(string)
	return e
}

// olderThan reports whether version a is older than b, both x.y.z.
func olderThan(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}
