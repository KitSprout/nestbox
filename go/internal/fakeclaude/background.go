package fakeclaude

import (
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
)

// What claude --bg does here (measured with 2.1.352 on macOS and 2.1.358 on
// Linux, each once): it opens a session that a supervisor holds, with
// the message as its first turn, counted as the user's, and prints the session's
// short id, which is jobId in the record sessions/<pid>.json beside the whole
// sessionId, which begins with it. It ignores --session-id and says so. A
// --settings file and the caller's environment arrive in its hooks. With
// --name the title stays; without it, a name given with --remote-control does
// not. Neither its command line nor that of a parent holds a name or an id of the
// session (heldBy). `claude stop <id>` ends and archives the session.
// Archived in the app, its process went on and still took a line, its
// bridgeSessionId became empty and its debug log said so.
// Its record is there 11 to 24 ms before its hook of SessionStart runs, and
// bridgeSessionId in it some 0.7 s later (Linux).
//
// Not measured, so only the stand-in's own choice: the words it prints (the
// short id alone is measured); whether the id is printed before the hook of
// SessionStart runs, while it does or after (nothing waits for the other here, so
// either may come first); what its record says while that hook runs ("idle" here), and
// what becomes of a line that comes then (it is kept, as one that comes in a turn;
// without a message it begins a turn once the hook has ended); that stop takes no
// other id than the short one, how long it waits and what it says when the session
// goes on; the record of an ended session (it stays); how a session ends that nobody
// stops (the stand-in's session ends once its folder is gone or after orphanLimit);
// which hooks run when the supervisor ends (none here; the real session ends about a
// minute later, this one at once); what follows "session_" in the id of the backend;
// the words about a --settings file that is not there. The real supervisor holds all
// sessions; here each has one of its own, which ends with it.
//
// Without --permission-mode, and with no mode set in a settings file, it begins in auto, not in
// default as a session of a service does (macOS, 2.1.352, twice). The stand-in reads no mode in a
// settings file.
//
// The word after --remote-control is the session's name and starts no turn (2.1.358).

// heldBy are the command lines of a session of claude --bg, last, and of its
// parents, first the one that has none (2.1.358, Linux; of the second the options are
// not known).
var heldBy = [][]string{{"claude", "daemon", "run", "--origin", "transient", "--spawned-by", "{}"}, {"claude", "bg-pty-host"},
	{"claude", "bg-spare", "--bg-spare", "/tmp/fake-spare.sock"}}

// backgroundSession is what a session of claude --bg is told, by a file in its
// folder that is its standard input and its parents': a command line would show
// it, and its hooks would inherit a variable.
type backgroundSession struct {
	Cwd       string `json:"cwd"` // the folder of the session
	Dir       string `json:"dir"`
	Job       string `json:"job"`
	Local     string `json:"local"`
	Bridge    string `json:"bridge"`
	Name      string `json:"name"`
	DebugFile string `json:"debug_file"`
	Settings  string `json:"settings"`
	Message   string `json:"message"`
	Mode      string `json:"mode"`
}

// heldSession reads what the process of heldBy that args name was told; false for
// a command that a person typed.
func heldSession(args []string) (s backgroundSession, ok bool) {
	if !slices.ContainsFunc(heldBy, func(line []string) bool { return slices.Equal(line[1:], args) }) {
		return s, false
	}
	st, err := os.Stdin.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return s, false
	}
	b := make([]byte, st.Size())
	if _, err := os.Stdin.ReadAt(b, 0); err != nil || json.Unmarshal(b, &s) != nil {
		return s, false
	}
	return s, s.Dir != ""
}

// startHeld starts the process of heldBy at place i, told as this one or by in.
// The supervisor runs in the home folder and the session in its own.
func startHeld(i int, in *os.File, env []string, cwd string) (*os.Process, error) {
	if i == 0 {
		cwd = os.Getenv("HOME")
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	defer null.Close()
	return os.StartProcess(exe, heldBy[i], &os.ProcAttr{Dir: cwd, Files: []*os.File{in, null, null}, Env: env, Sys: &syscall.SysProcAttr{Setsid: i == 0}})
}

// holdBackground is a process of heldBy: the session itself, or a parent, which
// starts the next one and ends with it.
func holdBackground(c Control, args []string, s backgroundSession) {
	i := slices.IndexFunc(heldBy, func(line []string) bool { return slices.Equal(line[1:], args) })
	if i < len(heldBy)-1 {
		parent := os.Getppid()
		if p, err := startHeld(i+1, os.Stdin, os.Environ(), s.Cwd); err == nil {
			go func() {
				_, _ = p.Wait()
				os.Exit(0)
			}()
			for i == 0 || os.Getppid() == parent {
				_ = clock.Sleep(context.Background(), clock.Real(), 50*time.Millisecond)
			}
		}
		os.Exit(0)
	}
	cv := &session{session: c.Background, dir: s.Dir, id: "bg_" + s.Local, debugFile: s.DebugFile, records: c.RecordDir,
		version: c.Version, job: s.Job, local: s.Local, bridge: s.Bridge, detached: true, title: s.Name, parent: os.Getppid(), startMode: s.Mode}
	cv.write("pid", strconv.Itoa(os.Getpid()))
	cv.live(s.Settings, s.Message)
}

// claudeOption matches an option of claude's help: its names, then what it takes.
var claudeOption = regexp.MustCompile(`^  (-[^ ,]+(?:, -[^ ,]+)*)(?: ([<\[])([^>\]]*)[>\]])?(?:  |$)`)

// taking is how many arguments after it an option takes.
type taking int

const (
	noArgument  taking = iota
	oneArgument        // the next one, whatever it is
	mayHaveOne         // the next one unless it is an option
	allThatCome        // all up to the next option
)

// claudeOptions reads the options that claude's help defines, by each name.
func claudeOptions(help string) map[string]taking {
	out := map[string]taking{}
	for _, l := range strings.Split(help, "\n") {
		m := claudeOption.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		t := noArgument
		switch {
		case strings.HasSuffix(m[3], "..."):
			t = allThatCome
		case m[2] == "<":
			t = oneArgument
		case m[2] == "[":
			t = mayHaveOne
		}
		for _, name := range strings.Split(m[1], ", ") {
			out[name] = t
		}
	}
	return out
}

// bgOpts is what a run of claude --bg is given.
type bgOpts struct {
	name, message, debug, settings, mode string // mode is "" without the option
	remote, sessionID                    bool
}

// parseBg reads the arguments of claude --bg by the options of its help: refused
// is why claude would not take them, and unbuilt what the stand-in does not do. An
// option that claude has and its help does not list is refused here too.
func parseBg(help string, args []string) (o bgOpts, refused, unbuilt string) {
	options := claudeOptions(help)
	var words []string
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") || args[i] == "-" {
			words = append(words, args[i])
			continue
		}
		name, value, inline := strings.Cut(args[i], "=")
		t, known := options[name]
		if !known {
			return o, fill("option_refused", "option", name), ""
		}
		following := func() bool { return i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") }
		switch {
		case inline || t == noArgument:
		case t == oneArgument:
			if i++; i >= len(args) {
				return o, "fakeclaude: " + name + " has no value", ""
			}
			value = args[i]
		case t == mayHaveOne && following():
			i++
			value = args[i]
		case t == allThatCome:
			if !following() {
				return o, "fakeclaude: " + name + " has no value", ""
			}
			for following() {
				i++
			}
		}
		switch name {
		case "-n", "--name":
			o.name = value
		case "--debug-file":
			o.debug = value
		case "--permission-mode":
			o.mode = value
		case "--settings":
			if _, err := readSettings(value); err != nil {
				return o, "fakeclaude: --settings: " + err.Error(), ""
			}
			o.settings = value
			if abs, err := filepath.Abs(value); err == nil && !strings.HasPrefix(strings.TrimSpace(value), "{") {
				o.settings = abs
			}
		case "--remote-control":
			o.remote = true
		case "--session-id":
			o.sessionID = true
		case "-r", "--resume", "-c", "--continue", "--from-pr", "--fork-session":
			return o, "", name
		}
	}
	if len(words) > 1 {
		return o, "", "more than one message"
	}
	if len(words) == 1 {
		o.message = words[0]
	}
	return o, "", ""
}

// bgIDs gives a new session its short id, the id its hooks are given (which
// begins with the short id) and its id at the backend.
func bgIDs() (job, local, bridge string) {
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%d-%d", os.Getpid(), clock.Real().Now().UnixNano())
	job = fmt.Sprintf("%08x", h.Sum32())
	s := sha1.Sum([]byte(job))
	local = fmt.Sprintf("%s-%x-%x-%x-%x", job, s[0:2], s[2:4], s[4:6], s[6:12])
	return job, local, "session_fake" + job
}

// background is claude --bg: it starts the session, held by processes of their
// own that outlive this one, and prints its short id once the session's process is
// there.
func background(c Control, args []string) {
	begin(c, "background", args, "")
	fail := func(why string) {
		fmt.Fprintln(os.Stderr, why)
		os.Exit(1)
	}
	o, refused, unbuilt := parseBg(claudeHelp(c), args)
	if refused != "" {
		fail(refused)
	}
	if unbuilt != "" {
		violation(c.RecordDir, "claude --bg with "+unbuilt+" is not built into the stand-in")
		os.Exit(1)
	}
	job, local, bridge := bgIDs()
	if !o.remote {
		bridge = ""
	}
	s := backgroundSession{Dir: filepath.Join(c.Background.Dir, "bg", job), Job: job, Local: local, Bridge: bridge,
		Name: o.name, DebugFile: o.debug, Settings: o.settings, Message: o.message, Mode: cmp.Or(o.mode, "auto")}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		fail("fakeclaude: " + err.Error())
	}
	s.Cwd, _ = os.Getwd()
	b, _ := json.Marshal(s)
	file := filepath.Join(s.Dir, "session.json")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		fail("fakeclaude: " + err.Error())
	}
	in, err := os.Open(file)
	if err != nil {
		fail("fakeclaude: " + err.Error())
	}
	if _, err := startHeld(0, in, detachedEnv(c.RecordDir), ""); err != nil {
		fail("fakeclaude: the session did not start: " + err.Error())
	}
	if !within(15*time.Second, func() bool { return pidOf(s.Dir) != 0 }) {
		fail("fakeclaude: the session did not start")
	}
	if o.sessionID {
		fmt.Println("--session-id is ignored with --bg")
	}
	fmt.Println(fill("opened_job", "job", job))
}

// detachedEnv is this process's environment for one whose output nobody reads:
// what the race detector reports goes to files in records (raceLog).
func detachedEnv(records string) []string {
	env := os.Environ()
	if records == "" || strings.Contains(records, " ") { // the detector divides its options at spaces
		return env
	}
	env = slices.DeleteFunc(env, func(v string) bool { return strings.HasPrefix(v, "GORACE=") })
	return append(env, "GORACE="+strings.TrimSpace(os.Getenv("GORACE")+" log_path="+filepath.Join(records, raceLog)))
}

// pidOf is the process id of the session of claude --bg in dir, 0 before it has
// one.
func pidOf(dir string) int {
	b, _ := os.ReadFile(filepath.Join(dir, "pid"))
	pid, _ := strconv.Atoi(string(b))
	return max(pid, 0)
}

// within waits until ok holds, for limit at most.
func within(limit time.Duration, ok func() bool) bool {
	deadline := clock.Real().Now().Add(limit)
	for !ok() {
		if !clock.Real().Now().Before(deadline) {
			return false
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
	return true
}

// stopBackground is claude stop <id>: it ends the session of that id and
// archives it, and is done once the session's process is gone.
func stopBackground(c Control, args []string) {
	begin(c, "stop", args, "")
	fail := func(why string) {
		fmt.Fprintln(os.Stderr, "fakeclaude: "+why)
		os.Exit(1)
	}
	if len(args) != 2 {
		fail("stop takes the id of one session")
	}
	dir := filepath.Join(c.Background.Dir, "bg", args[1])
	pid := pidOf(dir)
	if pid == 0 || filepath.Base(dir) != args[1] {
		fail("no session " + args[1])
	}
	if err := os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600); err != nil {
		fail(err.Error())
	}
	limit := 10 * time.Second
	if c.StopWithinMS > 0 {
		limit = time.Duration(c.StopWithinMS) * time.Millisecond
	}
	if !within(limit, func() bool { return syscall.Kill(pid, 0) != nil }) {
		fail("the session " + args[1] + " still runs")
	}
}

// archiveInApp is what the app's archiving does to a session that claude --bg
// opened: its process goes on, its record says no bridge session any more and
// its debug log says so.
func (cv *session) archiveInApp() {
	cv.changeRecord(func() { cv.archived, cv.bridge = true, "" })
	appendLines(cv.debugFile, fill("session_archived_elsewhere"))
}
