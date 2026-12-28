// Package claudecmd is nestbox claude: it opens Claude Code in the current
// folder in place of this process.
package claudecmd

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
	"nestbox/internal/textfmt"
)

// The operations of nestbox claude.
const (
	opClaudeHere = "claude_here"
	opOpened     = "sessions_open"
	// claudeTimeout is how long nestbox claude waits for the answer to one: a
	// warden that takes longer is gone round, for Claude Code is also what
	// repairs nestbox.
	//
	//nestbox:fixed claude_ask_timeout
	claudeTimeout = 5 * time.Second
)

// entryFolder is the short name of the entry.
const entryFolder = "entry"

// claudeHere is where nestbox claude was run and what it opens there, as the
// warden's query gives it.
type claudeHere struct {
	Folder        string `json:"folder"`
	Version       string `json:"version"`
	Exe           string `json:"exe"`
	ConfigDir     string `json:"config_dir"`
	RemoteControl bool   `json:"remote_control"`
}

// Open opens Claude Code in the current folder, when a listed folder
// holds it: this process becomes Claude Code, so it returns only when it did
// not.
func Open(r *console.Run, args []string) int {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	dir, err := r.Env.Getwd()
	if err != nil {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The current folder cannot be read: " + err.Error() + "."})
	}
	here, up, err := askHere(r, dir)
	if err != nil {
		return r.CallFailed(err)
	}
	if here.Folder == "" {
		return r.PrintError(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
			Message: dir + " is not in a folder nestbox lists.",
			Where:   "Run 'nestbox add " + textfmt.ShellPath(dir) + "' to list it, then 'nestbox claude' again."})
	}
	if e := usableClaude(here, up); e != nil {
		return r.PrintError(e)
	}
	if !up {
		why := "nestbox is not running or does not answer"
		if away := switchlog.Away(r.Env.Layout.SwitchJournal()); away != "" {
			why = away
		}
		r.ErrOut.Diagnostic("warning", why+"; Claude Code opens without it.")
	}
	plan := planClaude(args, here.RemoteControl, r.Env.Terminal)
	if plan.listed && up {
		// A refusal (run by a session, no terminal of its own) does not stop
		// the opening: the session is then not in the list.
		_, _ = askClaude(r, opOpened, map[string]string{"dir": dir, "session_id": plan.session, "version": here.Version})
	}
	if r.Env.Exec == nil {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: "Claude Code cannot be opened here."})
	}
	err = r.Env.Exec(here.Exe, append([]string{here.Exe}, plan.args...), claudeEnv(r.Env.Environ(), here.ConfigDir))
	return r.PrintError(&api.Error{Code: "claude_unavailable", Exit: api.ExitNoClaude,
		Message: fmt.Sprintf("%s could not be started: %v.", here.Exe, err)})
}

// askHere asks the warden about dir; up is false when the answer is made
// from what the keeper's state file holds. The error is the reason when
// neither tells anything.
func askHere(r *console.Run, dir string) (here claudeHere, up bool, err error) {
	resp, err := askClaude(r, opClaudeHere, map[string]string{"dir": dir})
	if err == nil && !resp.OK {
		err = errors.New("no reason given")
		if resp.Error != nil {
			err = resp.Error
		}
	}
	if err == nil {
		if err = json.Unmarshal(resp.Data, &here); err == nil {
			return here, true, nil
		}
	}
	var e *api.Error
	if errors.As(err, &e) && (e.Code == console.CodeOtherUser || e.Code == console.CodeNotInstalled) || r.Env.Offline == nil {
		return claudeHere{}, false, err
	}
	off, offErr := r.Env.Offline()
	if offErr != nil || len(off.Specs) == 0 {
		return claudeHere{}, false, err
	}
	return offlineHere(off, decl.ServiceKindsOf(r.Env.Decls).Are(decl.JudgedOnline), dir), false, nil
}

// offlineHere is what the specs say of dir: the folder that holds it, with the entry's
// executable, as every service's version but one on trial is the entry's. "of" says
// for a kind whether its services are folders' Remote Control servers.
func offlineHere(o console.Offline, of func(kind string) bool, dir string) claudeHere {
	dirs := []string{dir}
	if real, err := fsx.RealPath(dir); err == nil {
		dirs = append(dirs, real)
	}
	sp, ok := ipc.SpecAt(o.Specs, of, dirs...)
	if !ok {
		sp, ok = ipc.SpecAt(ipc.Respelled(o.Specs, fsx.RealPath), of, dirs...)
	}
	if !ok {
		return claudeHere{}
	}
	if i := slices.IndexFunc(o.Specs, func(s ipc.LaunchSpec) bool { return s.Service == ipc.Folder(entryFolder) && s.Exe != "" }); i >= 0 {
		sp.Exe, sp.Env = o.Specs[i].Exe, o.Specs[i].Env
	}
	h := claudeHere{Folder: sp.Name, Exe: sp.Exe, RemoteControl: o.RemoteControl}
	for _, kv := range sp.Env {
		if v, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
			h.ConfigDir = v
		}
	}
	return h
}

// usableClaude says why there is no Claude Code to open; nil when there is.
func usableClaude(h claudeHere, up bool) *api.Error {
	e := &api.Error{Code: "claude_unavailable", Exit: api.ExitNoClaude, Message: "nestbox has no usable Claude Code.",
		Where: "Run 'nestbox install' to get one."}
	if up {
		e.Where = "Run 'nestbox update run' to get one."
	}
	if h.Exe == "" {
		return e
	}
	if fi, err := os.Stat(h.Exe); err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
		e.Message = h.Exe + " is missing or cannot be run."
		return e
	}
	return nil
}

// askClaude is call with nestbox claude's own short wait for the answer.
func askClaude(r *console.Run, op string, args any) (api.Response, error) {
	type answer struct {
		resp api.Response
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		resp, err := r.Call(op, args)
		got <- answer{resp, err}
	}()
	t := r.Env.Clock.NewTimer(claudeTimeout)
	defer t.Stop()
	select {
	case a := <-got:
		return a.resp, a.err
	case <-t.C():
		return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown,
			Message: fmt.Sprintf("The nestbox warden did not answer within %s.", claudeTimeout)}
	}
}

// claudeCommands are Claude Code's own commands: with one of them as the
// first word no session opens.
var claudeCommands = []string{"accept-program", "agents", "attach", "auth", "auto-mode", "bridge", "daemon", "doctor", "gateway", "import",
	"install", "kill", "logs", "mcp", "plugin", "plugins", "project", "purge", "rc", "remote", "remote-control",
	"respawn", "rm", "sandbox", "self-hosted-runner", "setup-token", "stop", "sync", "ultrareview", "update", "upgrade"}

// Claude Code's options that open no session in this terminal, and those
// that say which session opens.
var (
	claudeNoSession = []string{"--print", "--help", "--version", "--bg", "--background", "--cloud", "--remote", "--desktop", "--environment"}
	claudeWhich     = []string{"--continue", "--resume", "--fork-session", "--from-pr", "--teleport"}
	shortFlags      = regexp.MustCompile(`^-[a-zA-Z]+$`)
)

// claudePlan is how Claude Code is opened: its arguments, whether the session
// is one to list, and its id when it is known.
type claudePlan struct {
	args    []string
	listed  bool
	session string
}

// planClaude adds to the user's arguments, which all stay as they are,
// --remote-control and the id of a new session. Nothing is added, and nothing
// is listed, when no session opens in this terminal.
func planClaude(user []string, remoteControl, terminal bool) claudePlan {
	plain := claudePlan{args: user}
	if !terminal || len(user) > 0 && slices.Contains(claudeCommands, user[0]) {
		return plain
	}
	end := len(user) // the options end at a "--"
	if i := slices.Index(user, "--"); i >= 0 {
		end = i
	}
	which, session := false, ""
	for i, a := range user[:end] {
		name, value, has := strings.Cut(a, "=")
		switch {
		case slices.Contains(claudeNoSession, name):
			return plain
		case name == "--remote-control" || name == "--rc":
			remoteControl = false
		case name == "--session-id":
			which = true
			if !has && i+1 < end {
				value = user[i+1]
			}
			session = value
		case slices.Contains(claudeWhich, name):
			which = true
		case shortFlags.MatchString(a):
			switch {
			case a == "-p" || a == "-h" || a == "-v" || a == "-cp" || a == "-pc":
				return plain
			case a[1] == 'c' || a[1] == 'r':
				which = true
			}
		case strings.HasPrefix(a, "-r"): // -r<id>
			which = true
		}
	}
	p := claudePlan{listed: true, session: session}
	if !which {
		if p.session = newUUID(); p.session != "" {
			p.args = []string{"--session-id", p.session}
		}
	}
	// --remote-control takes a name when a word follows it, so an option
	// follows it here, or it comes last of the options.
	switch {
	case !remoteControl:
		p.args = append(p.args, user...)
	case len(p.args) > 0:
		p.args = append(append([]string{"--remote-control"}, p.args...), user...)
	default:
		p.args = append(append(append(p.args, user[:end]...), "--remote-control"), user[end:]...)
	}
	return p
}

// newUUID is a random session id in the form Claude Code takes; "" when the
// system gives no random bytes.
func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// claudeEnv is the terminal's environment for Claude Code: without what
// nestbox gives its services (the command may be typed inside a session of
// one), with its updates off, which are nestbox's, and with the config
// folder install set.
func claudeEnv(environ []string, configDir string) []string {
	set := map[string]string{"DISABLE_AUTOUPDATER": "1", "DISABLE_UPDATES": "1"}
	if configDir != "" {
		set["CLAUDE_CONFIG_DIR"] = configDir
	}
	var out []string
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if _, ours := set[k]; ours || strings.HasPrefix(k, "NESTBOX_") || k == "CLAUDE_CODE_PLUGIN_DIRS" {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range set {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}
