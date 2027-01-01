// Package console is one run of the command line as every command works with
// it: its environment, the declared commands, what it prints and asks, and its
// requests to the warden.
package console

import (
	"bufio"
	"io"
	"os"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/textfmt"
)

// Reason codes of the errors the command line itself gives.
const (
	CodeWardenDown   = "warden_down"
	CodeNotInstalled = "not_installed"
	CodeOtherUser    = "other_user"
)

// Client sends one request to the warden and returns its response. An error
// that is an *api.Error says the request did not reach a warden (none runs,
// the socket is another user's); an error wrapping api.ErrNotSent says the
// request was not sent whole; any other error leaves the outcome of the
// request unknown.
type Client interface {
	Call(req api.Request) (api.Response, error)
}

// Env is everything a run of the command line depends on.
type Env struct {
	Decls  []*decl.Decl
	Client Client
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Terminal says the command's input and output are a real terminal; the
	// warden still checks the caller's ancestry itself.
	Terminal bool
	// Signals starts hearing the interrupt and hang-up signals for a
	// confirmation question and returns the channel and the call that stops hearing them;
	// nil uses the process's own signals.
	Signals func() (<-chan os.Signal, func())
	// Zone is the zone times are printed in; nil is the host's.
	Zone  *time.Location
	Clock clock.Clock
	// FollowScale multiplies the wait for a confirmed change still being
	// applied; 0 is 1. Only a test build sets it.
	FollowScale float64
	// Layout is the data location, for the commands that read it without
	// the warden (logs, diag).
	Layout layout.Layout
	// Version is this program's version; Reader the database format version
	// it reads.
	Version string
	Reader  int
	// TestBuild says this is the tests' own build, which version --json
	// reports.
	TestBuild bool
	// Setup runs the install steps of this host (name install) or removes
	// it (name uninstall); the command line only checks the command line and
	// shows the error it returns. With opts.JSON it gives back its result
	// line, which the command line prints as JSON.
	Setup func(name string, opts SetupOptions) (code int, result string, err error)
	// Getwd, Environ and Exec are the current folder, the environment and
	// the call that makes this process another program, which returns only
	// when it fails, for nestbox claude; without Exec it opens nothing, and
	// the other two are the process's own when nil.
	Getwd   func() (string, error)
	Environ func() []string
	Exec    func(exe string, argv, env []string) error
	// Offline reads what nestbox claude goes by when the warden does not
	// answer.
	Offline func() (Offline, error)
	// FromClaude says whether a Claude Code process is among this command's
	// ancestors, and Folders the short names of the listed folders, for the
	// commands of extensions; nil: no, and not known.
	FromClaude func() bool
	Folders    func() []string
	// Installed are the names of the installed extensions with where each is from, read
	// without the warden; nil: not known.
	Installed func() map[string]string
	// Host gives this host's name, for the answers made without the warden;
	// nil: not known.
	Host func() string
	// KeysMode makes the terminal hand over each key as it is pressed, for a
	// menu, and gives the call that puts it back; nil, or an error: this
	// terminal cannot show a menu.
	KeysMode func() (restore func(), err error)
	// Window gives the columns and rows of the window a menu is drawn in; nil:
	// as wide as Out, and as high as the menu.
	Window func() (columns, rows int)
	// Browse opens an address in the user's browser; nil: there is none.
	Browse func(url string) error
	// OutDir is where diag bundle writes its archive; empty: the current
	// folder.
	OutDir string
	// Out and Err say how standard output and standard error are laid out
	// (styled for a person's terminal, else plain); the zero value is plain.
	Out, Err textfmt.Stream
}

// SetupOptions are the options of install and uninstall.
type SetupOptions struct {
	Purge bool   // uninstall --purge
	Entry string // install --entry <path>; "" when not given
	// Version is that of install --version <X.Y.Z>; "" for the running program.
	Version string
	// Update has install bring the newest release for nestbox update, where the stored data
	// is of a later version than the program; else it does nothing and leaves Install as it is.
	Update bool
	// JSON says the run is --json: the steps write their own lines to
	// standard error and give back their result line instead of printing it.
	JSON bool
	// Install, with JSON or Update, is filled with the answer of an install, whether it
	// succeeded or not; one that never came to run leaves it as it is.
	Install *InstallForm
}

// InstallForm is the answer of nestbox install --json. It is given when the
// install failed too.
type InstallForm struct {
	Outcome string  `json:"outcome" doc:"installed: this version is in place, or its switch is handed on to nestbox's own start; already_installed: nothing was to be done; needs_login: a first install ended without a login, so nestbox does not run yet; needs_confirmation: going back to an earlier version loses or changes what detail says, and nobody was there to say yes; failed" is:"installed, already_installed, needs_login, needs_confirmation or failed"`
	Version string  `json:"version" doc:"the version that was installed"`
	From    *string `json:"from" doc:"the version before, where another one was in place" is:"text or null"`
	// Stage and what follows it say how a switch of versions failed.
	Stage      *string            `json:"stage" doc:"the stage of the change of version that failed, or in which it was handed on: fetch, check, backup, convert, keeper or start" is:"text or null"`
	Code       *string            `json:"code" doc:"why it failed, as one word: no_space, data_too_new, data_too_old, switch_running, file_refused, not_recorded, convert_failed, start_failed, cut_off, cancelled, unknown_run, no_service_manager, or claude_minimum (no Claude Code was found that is new enough for this version) and fetch_failed (one was found and did not come); of a release that --version names also platform (the platform updates nestbox), no_such_version, fetch_failed, no_release_key, or why it was refused: missing_assets, release_info, unsigned, bad_signature, hash_mismatch or unreadable" is:"text or null"`
	Detail     *string            `json:"detail" doc:"why it failed, in words" is:"text or null"`
	Log        *string            `json:"log" doc:"the log file that says more" is:"text or null"`
	Extensions []InstallExtension `json:"extensions" doc:"the installed extensions that do not run on this version"`
	NotOnline  []InstallNotOnline `json:"not_online" doc:"the folders whose service was online before and did not come online on this version"`
	CopyAt     *string            `json:"copy_at" doc:"when the copy of the stored data was made that a change to an earlier version goes back to" is:"time or null"`
	Entry      *string            `json:"entry" doc:"the state of the host's entry, as status names it" is:"text or null"`
	Message    string             `json:"message" doc:"the result as a person reads it"`
	Host       string             `json:"host" doc:"the name of the host"`
	Schema     int                `json:"schema" doc:"the version of this answer's form"`
}

// InstallExtension is an extension that does not run on the version.
type InstallExtension struct {
	Name    string `json:"name" doc:"its name"`
	Version string `json:"version" doc:"its version"`
	Reason  string `json:"reason" doc:"why it does not run"`
}

// InstallNotOnline is a folder whose service did not come online.
type InstallNotOnline struct {
	Folder string `json:"folder" doc:"its short name"`
	Reason string `json:"reason" doc:"why it is not online"`
}

// Offline is what nestbox claude goes by when the warden does not answer:
// the launch specs the keeper's state file holds, and whether Remote
// Control is on by the confirmed settings.
type Offline struct {
	Specs         []ipc.LaunchSpec
	RemoteControl bool
}

// Run is one run of the command line.
type Run struct {
	Env   Env
	Table *Table
	cid   string // the correlation id of the run's requests
	made  bool   // the last answer has the public form its request asked for
	host  string // the host's name as the warden last gave it
	JSON  bool   // --json
	// Out and ErrOut are the renderers of standard output and standard
	// error; every line a command prints goes through one of them.
	Out, ErrOut *textfmt.Out
	// Quiet is -q and Limit the --limit given (-1: none), the options a list
	// takes.
	Quiet bool
	Limit int
	// Fields are the names --fields gives and Verbose is --verbose; of an
	// answer whose form is documented, Pick is what both ask for.
	Fields  []string
	Verbose bool
	Pick    decl.Pick
	// Plain is set for a list whose default cut does not apply: it has
	// options that make it a growing list, and none was given.
	Plain bool
	// Filtered is set when an option other than the shared output and list
	// options was given: an empty list then means nothing matches.
	Filtered bool
	Zone     *time.Location
	// Cmd is the command being run.
	Cmd Command
	// OwnWords are the first words of nestbox's own commands, the removed
	// ones included: an old word still answers with its new form.
	OwnWords []string
	in       *bufio.Reader // what is typed at the questions
	// Sig gives the interrupt and hang-up signals once Hear was called; stop
	// ends that.
	Sig  <-chan os.Signal
	stop func()
}

// New makes the run of a command line. What env leaves nil is the
// process's own, but for the input, which is then empty.
func New(env Env, args []string) *Run {
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	if env.Stdout == nil {
		env.Stdout = os.Stdout
	}
	if env.Stderr == nil {
		env.Stderr = os.Stderr
	}
	if env.Clock == nil {
		env.Clock = clock.Real()
	}
	if env.Zone == nil {
		env.Zone = time.Local
	}
	if env.Getwd == nil {
		env.Getwd = os.Getwd
	}
	if env.Environ == nil {
		env.Environ = os.Environ
	}
	r := &Run{Env: env, Table: NewTable(env.Decls), Zone: env.Zone, Limit: -1, cid: logx.NewCID(env.Clock.Now()),
		in: bufio.NewReader(env.Stdin)}
	r.Out, r.ErrOut = streams(env, args)
	r.Out.SetHints(r.ErrOut)
	return r
}

// Close ends the run: the signals are the process's own again.
func (r *Run) Close() {
	if r.stop != nil {
		r.stop()
	}
}

// streams makes the renderers of the two streams: each as the environment
// laid it out, both plain when the command line has --plain.
func streams(env Env, args []string) (out, errOut *textfmt.Out) {
	o, e := env.Out, env.Err
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "--plain" {
			o.Mode, e.Mode = textfmt.Plain, textfmt.Plain
			break
		}
	}
	return textfmt.New(env.Stdout, o.Mode, o.Width), textfmt.New(env.Stderr, e.Mode, e.Width)
}
