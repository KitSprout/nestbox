// Package fakeclaude is the stand-in for the Claude Code executable in
// nestbox's tests. It imitates the parts nestbox runs: --version, --help,
// remote-control --help, remote-control as a service, auth status (--json and
// --text), auth login on a terminal, plugin commands (recorded only), and
// print mode with stream-json input
// answering a usage read, and a session opened in a terminal as a process that only
// stays. Tests
// that need more of Claude Code add keys to Control and modes here.
//
// Two ways run it: cmd/fakeclaude is a thin executable around Main, for
// tests that run built programs; and a unit test binary runs itself as the
// stand-in (RunIfAsked in its TestMain, Setup for the executable and
// environment), which needs no build.
//
// A JSON control file steers it: the path in FAKECLAUDE_CONTROL, else
// control.json beside the executable; a missing file or key takes the
// default. It never writes into the account's own Claude Code files:
// everything it writes goes to folders the control file names.
package fakeclaude

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
)

//go:embed help-2.1.358.txt
var helpText string

// claudeHelpText is what claude --help of DefaultVersion prints.
//
//go:embed claude-help-2.1.358.txt
var claudeHelpText string

// DefaultHelp is the remote-control --help text the stand-in prints unless
// the control file replaces it: the help of DefaultVersion.
func DefaultHelp() string { return helpText }

// CheckOutput is what a good, logged-in Claude Code prints for the commands of
// its check, for a test's Claude Code that runs nothing.
func CheckOutput(args ...string) []byte {
	switch strings.Join(args, " ") {
	case "remote-control --help":
		return []byte(helpText)
	case "--help":
		return []byte(claudeHelpText)
	case "daemon --help":
		return []byte(fill("daemon_help") + "\n")
	case "plugin --help":
		return []byte(fill("plugin_help") + "\n")
	case "workspace-trust --json --trust-only":
		return []byte(fill("trust_answer", "dir", "/srv/web"))
	case "auth status --text":
		return []byte(fill("login_text", "method", "Claude Max account") + "\n" + fill("login_window", "earlier", "2027-01-28", "later", "2027-01-30",
			"exact", "2027-01-30T10:00:00.000Z") + "\n")
	case "auth status --json":
		return []byte(fill("login_method"))
	}
	return nil
}

// DefaultVersion is the version the stand-in reports unless the control
// file or its folder names another: the Claude Code version in use when
// the stand-in was last compared with the real program.
const DefaultVersion = "2.1.358"

// EnvControl names the variable that holds the control file's path; EnvRun,
// set to 1, makes a test binary that calls RunIfAsked act as the stand-in.
const (
	EnvControl = "FAKECLAUDE_CONTROL"
	// EnvControlPassed names the control file too, under a name the program's
	// test build hands on to the processes it starts (it passes the variables
	// beginning NESTBOX_TEST_ and no others), for a copy of the stand-in that
	// was downloaded and so has no control file beside it.
	EnvControlPassed = "NESTBOX_TEST_FAKECLAUDE_CONTROL"
	EnvRun           = "FAKECLAUDE_RUN"
)

// Control steers the stand-in.
type Control struct {
	// Version is what --version reports; default DefaultVersion.
	Version string `json:"version,omitempty"`
	// VersionOutput replaces the whole --version output when set.
	VersionOutput string `json:"version_output,omitempty"`
	// HelpOmit leaves out the remote-control --help lines that contain one
	// of these texts.
	HelpOmit []string `json:"help_omit,omitempty"`
	// HelpText replaces the remote-control --help text when set.
	HelpText string `json:"help_text,omitempty"`
	// ClaudeHelpText replaces the claude --help text when set. A command that
	// it lists and the stand-in does nothing for ends at once.
	ClaudeHelpText string `json:"claude_help_text,omitempty"`
	// Auth is printed as auth status --json; AuthRaw replaces it with text
	// as it is. AuthExit is the exit code of both forms.
	Auth    map[string]any `json:"auth,omitempty"`
	AuthRaw string         `json:"auth_raw,omitempty"`
	// AuthText is what auth status --text prints.
	AuthText string `json:"auth_text,omitempty"`
	AuthExit int    `json:"auth_exit,omitempty"`
	// Login shapes auth login.
	Login Login `json:"login,omitempty"`
	// Usage shapes print mode with stream-json input.
	Usage Usage `json:"usage,omitempty"`
	// Trust is what `workspace-trust --json` prints; empty: the stand-in is a
	// version without that command.
	Trust string `json:"trust,omitempty"`
	// TrustRefused: `workspace-trust --json` is refused as by a real version
	// without the question.
	TrustRefused bool `json:"trust_refused,omitempty"`
	// PluginExit is the exit code of `plugin ...`, which otherwise ends with 0
	// and changes nothing; PluginError is then its line on standard error.
	PluginExit  int    `json:"plugin_exit,omitempty"`
	PluginError string `json:"plugin_error,omitempty"`
	// Plugins has the plugin commands change the user settings, as Plugin does.
	Plugins bool `json:"plugins,omitempty"`
	// Hang names the commands that never answer: "version", "help",
	// "auth", "login", "usage". The fake waits until it is killed.
	Hang []string `json:"hang,omitempty"`
	// Child names the commands that leave a child process in the fake's
	// process group, holding its output open, before they answer.
	Child []string `json:"child,omitempty"`
	// DelayMS makes the commands it names ("version", "help", "auth",
	// "login", "usage") answer only this many milliseconds after they
	// started, as a loaded host makes them.
	DelayMS map[string]int `json:"delay_ms,omitempty"`
	// HoldUntil has each command it names ("background" among them) go no further than its
	// record in RecordDir until the file is there: a test finds it at work for as long as
	// it needs, however busy the host is.
	HoldUntil map[string]string `json:"hold_until,omitempty"`
	// Service shapes remote-control run as a service.
	Service Service `json:"service,omitempty"`
	// Versions replaces Service for a copy whose folder is named by a version
	// (a downloaded one, versions/claude/<version>/claude): that copy
	// reports the version as its own and takes the service shape listed for it.
	Versions map[string]Service `json:"versions,omitempty"`
	// OpenWhile is a file: a session opened in a terminal stays while it
	// exists; empty ends it at once.
	OpenWhile string `json:"open_while,omitempty"`
	// Background shapes the sessions that `claude --bg` opens, as a Session
	// shapes those of a service: Dir holds a folder for each, <Dir>/bg/<short id>.
	// It needs Lines and Command, and Hooks for their hooks.
	Background *Session `json:"background,omitempty"`
	// StopWithinMS is how long `claude stop` waits for the session to end before
	// it gives up with exit 1; default 10 s.
	StopWithinMS int `json:"stop_within_ms,omitempty"`
	// Test is the process that the stand-in ends with; a control file written by
	// a test names the test's own.
	Test *TestProcess `json:"test,omitempty"`
	// RecordDir: each run writes <command>-<pid>.json there (a Record).
	RecordDir string `json:"record_dir,omitempty"`
}

// Login shapes auth login.
type Login struct {
	// Code is the code it accepts; default "good".
	Code string `json:"code,omitempty"`
	// URL is the login URL it prints; default a claude.ai OAuth URL.
	URL string `json:"url,omitempty"`
	// NoURL: it prints no URL and waits until it is killed.
	NoURL bool `json:"no_url,omitempty"`
	// ExitBeforeURL: it prints a line and exits 1 at once.
	ExitBeforeURL bool `json:"exit_before_url,omitempty"`
	// HangAfterCode: it reads the code and then waits until it is killed.
	HangAfterCode bool `json:"hang_after_code,omitempty"`
	// FailLines is how many lines it prints after a wrong code.
	FailLines int `json:"fail_lines,omitempty"`
}

// Usage shapes print mode with stream-json input.
type Usage struct {
	// Stream is a file of stream-json lines printed as they are once the
	// input is read; empty answers the requests, with one weekly row.
	Stream string `json:"stream,omitempty"`
	// ExitCode is the exit code once it answered.
	ExitCode int `json:"exit_code,omitempty"`
	// Silent: it prints nothing and exits with ExitCode.
	Silent bool `json:"silent,omitempty"`
}

// Record is what a run writes into RecordDir.
type Record struct {
	PID     int      `json:"pid"`
	PGID    int      `json:"pgid"`
	Args    []string `json:"args"`
	Env     []string `json:"env"`
	Cwd     string   `json:"cwd"`
	Entries []string `json:"entries"`         // the working folder's entries as it started
	Input   string   `json:"input,omitempty"` // the first input line, in print mode
	Child   int      `json:"child,omitempty"` // the child left in the group
}

func controlPath() string {
	for _, name := range []string{EnvControl, EnvControlPassed} {
		if p := os.Getenv(name); p != "" {
			return p
		}
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "control.json")
	}
	return ""
}

var versionName = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func loadControl() Control {
	var c Control
	if p := controlPath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &c)
		}
	}
	if exe, err := os.Executable(); err == nil {
		if v := filepath.Base(filepath.Dir(exe)); versionName.MatchString(v) {
			c.Version = v
			if s, ok := c.Versions[v]; ok {
				c.Service = s
			}
		}
	}
	if c.Version == "" {
		c.Version = DefaultVersion
	}
	if c.Login.Code == "" {
		c.Login.Code = "good"
	}
	if c.Login.URL == "" {
		c.Login.URL = fill("login_address", "client", "fake", "state", "fake")
	}
	return c
}

// childArg is the argument the fake starts its lingering child with.
const childArg = "__fakeclaude_child"

// RunIfAsked runs the stand-in, and exits, when EnvRun is 1; a test binary
// calls it first in its TestMain. A test binary started with a command but
// without its mark ends here: it would run all its tests, which would start it
// again, without end. One started with no argument, or with an option first,
// still runs its tests, as go test and a person start it. others are the
// variables that mark what else the binary stands in for.
func RunIfAsked(others ...string) {
	if os.Getenv(EnvRun) == "1" {
		Main()
	}
	marked := slices.ContainsFunc(others, func(name string) bool { return os.Getenv(name) != "" })
	if !marked && len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		fmt.Fprintf(os.Stderr, "fakeclaude: started with %q without %s in the environment\n", os.Args[1:], EnvRun)
		os.Exit(2)
	}
}

// Main runs the stand-in on the process's arguments and exits.
func Main() {
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "fakeclaude: no arguments")
		os.Exit(2)
	}
	c := loadControl()
	endWith(c.Test)
	if args[0] == childArg {
		waitForever()
	}
	if args[0] == sessionArg && len(args) >= 2 {
		converse(c, args[1:])
	}
	if held, ok := heldSession(args); ok {
		holdBackground(c, args, held)
	}
	switch {
	case len(args) == 1 && args[0] == "--version":
		begin(c, "version", args, "")
		if c.VersionOutput != "" {
			fmt.Print(c.VersionOutput)
		} else {
			fmt.Println(fill("version_answer", "version", c.Version))
		}
	case len(args) == 1 && args[0] == "--help":
		begin(c, "claude-help", args, "")
		fmt.Print(claudeHelp(c))
	case args[0] == "remote-control" && has(args, "--help"):
		begin(c, "help", args, "")
		printHelp(c)
	case args[0] == "daemon" && has(args, "--help"):
		begin(c, "daemon-help", args, "")
		fmt.Println(fill("daemon_help"))
	case len(args) >= 2 && args[0] == "auth" && args[1] == "status":
		begin(c, "auth", args, "")
		refuseOptions(checkAuthStatus(args))
		authStatus(c, args)
	case len(args) >= 2 && args[0] == "auth" && args[1] == "login":
		begin(c, "login", args, "")
		authLogin(c)
	case (has(args, "-p") || has(args, "--print")) && flag(args, "--input-format") == "stream-json":
		usageMode(c, args)
	case args[0] == "workspace-trust" && c.TrustRefused:
		begin(c, "workspace-trust", args, "")
		fmt.Fprintln(os.Stderr, fill("option_refused", "option", "--json"))
		os.Exit(1)
	case args[0] == "workspace-trust" && c.Trust != "":
		begin(c, "workspace-trust", args, "")
		fmt.Println(c.Trust)
	case args[0] == "plugin" && has(args, "--help"):
		begin(c, "plugin-help", args, "")
		fmt.Println(fill("plugin_help"))
	case args[0] == "plugin":
		begin(c, "plugin", args, "")
		if c.PluginExit != 0 {
			fmt.Fprintln(os.Stderr, c.PluginError)
			os.Exit(c.PluginExit)
		}
		if c.Plugins {
			if err := Plugin(filepath.Join(configDir(), "settings.json"), args[1:]...); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
	case args[0] == "remote-control":
		begin(c, "service", args, "")
		refuseOptions(checkOptions(effectiveHelp(c), args[1:]))
		serve(c, args)
	case (has(args, "--bg") || has(args, "--background")) && c.Background != nil:
		background(c, args)
	case args[0] == "stop" && c.Background != nil:
		stopBackground(c, args)
	case has(args, "--remote-control") || has(args, "--session-id"):
		begin(c, "interactive", args, "")
		for c.OpenWhile != "" {
			if _, err := os.Stat(c.OpenWhile); err != nil {
				break
			}
			_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
		}
	case slices.Contains(claudetext.ParseCommands(c.ClaudeHelpText), args[0]):
		begin(c, "command", args, "")
	default:
		fmt.Fprintf(os.Stderr, "fakeclaude: unsupported arguments %q\n", args)
		os.Exit(2)
	}
	os.Exit(0)
}

// begin records the run, leaves a child in the group and waits, forever or for a file,
// when the control file says so for this command.
func begin(c Control, cmd string, args []string, input string) {
	child := 0
	if has(c.Child, cmd) {
		child = startChild()
	}
	if c.RecordDir != "" {
		wd, _ := os.Getwd()
		var names []string
		if ents, err := os.ReadDir(wd); err == nil {
			for _, e := range ents {
				names = append(names, e.Name())
			}
		}
		pgid, _ := syscall.Getpgid(os.Getpid())
		r := Record{PID: os.Getpid(), PGID: pgid, Args: args, Env: os.Environ(), Cwd: wd, Entries: names, Input: input, Child: child}
		b, _ := json.Marshal(r)
		// Written aside and renamed, so a test never reads half a record.
		name := filepath.Join(c.RecordDir, fmt.Sprintf("%s-%d.json", cmd, os.Getpid()))
		if os.WriteFile(name+".tmp", b, 0o600) == nil {
			_ = os.Rename(name+".tmp", name)
		}
	}
	if has(c.Hang, cmd) {
		waitForever()
	}
	for file := c.HoldUntil[cmd]; file != ""; {
		if _, err := os.Stat(file); err == nil {
			break
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 20*time.Millisecond)
	}
	if d := c.DelayMS[cmd]; d > 0 {
		_ = clock.Sleep(context.Background(), clock.Real(), time.Duration(d)*time.Millisecond)
	}
}

// startChild starts the fake again as a child in this process group that
// holds this process's output open and waits forever; it returns its pid.
func startChild() int {
	exe, err := os.Executable()
	if err != nil {
		return 0
	}
	p, err := os.StartProcess(exe, []string{exe, childArg}, &os.ProcAttr{Files: []*os.File{nil, os.Stdout, os.Stderr}})
	if err != nil {
		return 0
	}
	return p.Pid
}

// waitForever blocks until the process is killed.
func waitForever() {
	for {
		_ = clock.Sleep(context.Background(), clock.Real(), time.Hour)
	}
}

func has(list []string, s string) bool {
	for _, a := range list {
		if a == s {
			return true
		}
	}
	return false
}

func flag(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(a, name+"=") {
			return a[len(name)+1:]
		}
	}
	return ""
}

// effectiveHelp is the remote-control help this copy has: the control
// file's text or the captured one, less the lines it omits. Its options are
// the ones a service of this copy accepts.
func effectiveHelp(c Control) string {
	text := helpText
	if c.HelpText != "" {
		text = c.HelpText
	}
	var b strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		skip := false
		for _, o := range c.HelpOmit {
			if strings.Contains(line, o) {
				skip = true
			}
		}
		if !skip {
			b.WriteString(line)
		}
	}
	return b.String()
}

// claudeHelp is the claude --help text this copy has.
func claudeHelp(c Control) string { return cmp.Or(c.ClaudeHelpText, claudeHelpText) }

func printHelp(c Control) { fmt.Print(effectiveHelp(c)) }

// refuseOptions ends the run as the real program ends a command whose
// arguments it does not accept: the error on standard error, exit 1.
func refuseOptions(why string) {
	if why == "" {
		return
	}
	fmt.Fprintln(os.Stderr, why)
	os.Exit(1)
}

func authStatus(c Control, args []string) {
	if has(args, "--text") {
		fmt.Print(c.AuthText)
		os.Exit(c.AuthExit)
	}
	if c.AuthRaw != "" {
		fmt.Print(c.AuthRaw)
	} else {
		if c.Auth == nil {
			fmt.Println(fill("login_status/logged_out"))
		} else {
			b, _ := json.Marshal(c.Auth)
			fmt.Println(string(b))
		}
	}
	os.Exit(c.AuthExit)
}
