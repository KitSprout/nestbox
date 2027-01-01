package claudecheck

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/decl"
)

// Capabilities are what nestbox relies on in Claude Code. What the executable alone
// tells of them Find finds out, each as finders says; the module that sees one of
// the others at work tells of it (core.SeeCapability).
var Capabilities = []decl.Capability{
	{Name: "start_options", Owner: "launch", Doc: "The options of claude remote-control that nestbox passes and those the settings add.",
		Patterns: []string{"service_help"}, Documented: true, Found: decl.FoundByHelp, Need: decl.Required,
		Without: "The version is not used."},
	{Name: "permission_mode", Owner: "launch", Doc: "The permission modes a service can start in.",
		Patterns: []string{"service_help"}, Documented: true, Found: decl.FoundByHelp, Need: decl.RequiredWhile, While: "folder.permission_mode",
		Without: "A version without a mode that a service has is not used."},
	{Name: "keep_environment", Owner: "launch", Doc: "A service that has no first session and still keeps its computer.",
		Patterns: []string{"keep_environment"}, Found: decl.FoundByText, Need: decl.RequiredWhile, While: "folder.create_session",
		Without: "The version is not used while a service has it."},
	{Name: "login_state", Owner: "login", Doc: "Whether anyone is logged in, and by which method.",
		Patterns: []string{"login_status", "login_method"}, Documented: true, Found: decl.FoundByAnswer, Need: decl.Required,
		Without: "The version is not used."},
	{Name: "login_end", Owner: "login", Doc: "The time by which the login ends.",
		Patterns: []string{"login_status"}, Documented: true, Found: decl.FoundByAnswer, Need: decl.Optional,
		Without: "The later end of the text form counts, and without that the end is unknown and nobody is reminded.",
		Lost:    "the time by which your login ends",
		Instead: "the day that Claude Code's text gives is used, and without that nobody reminds you; claude auth status shows the login"},
	{Name: "login_end_early", Owner: "login", Doc: "The day from which the login can end.",
		Patterns: []string{"login_window"}, Documented: true, Found: decl.FoundByAnswer, Need: decl.Optional,
		Without: "The reminder counts from the later end.",
		Lost:    "the day from which your login can end",
		Instead: "you are reminded by the later day, so the login can end before the reminder"},
	{Name: "account_identity", Owner: "login", Doc: "The address and the organization of the login.",
		Patterns: []string{"login_status"}, Found: decl.FoundByAnswer, Need: decl.Optional,
		Without: "The account is unknown and a change of it goes unnoticed.",
		Lost:    "which account is logged in",
		Instead: "nestbox does not notice a login to another account; claude auth status shows it"},
	{Name: "account_stop", Owner: "login", Doc: "The line of a service that ends since the host's account changed.",
		Patterns: []string{"needs_person"}, Documented: true, Found: decl.FoundByVersion, Since: "2.1.340", Need: decl.Optional,
		Without: "The read of the login alone finds the change.",
		Lost:    "the line that a service ends with when another account is logged in",
		Instead: "nestbox finds the change when it next reads the login"},
	{Name: "trust_query", Owner: "folders", Doc: "The place where the trust in a folder is recorded.",
		Patterns: []string{"trust_answer"}, Found: decl.FoundByAnswer, Need: decl.Optional,
		Without: "The documented rule decides.",
		Lost:    "where the trust in a folder is recorded",
		Instead: "nestbox goes by Claude Code's documented rule when you add a folder"},
	{Name: "consent_key", Owner: "setup", Doc: "The consent to Remote Control, written before a service asks for it.",
		Patterns: []string{"consent_key"}, Found: decl.FoundByText, Need: decl.Optional,
		Without: "The service asks, and a person answers once.",
		Lost:    "a way to agree to Remote Control beforehand",
		Instead: "a service asks once, and you answer it in a terminal"},
	{Name: "model_window", Owner: "sessions", Doc: "The size of the model's window in what the hooks are given.",
		Patterns: []string{"model_windows"}, Documented: true, Found: decl.FoundByVersion, Since: "2.1.345", Need: decl.Optional,
		Without: "The copied list gives the size.",
		Lost:    "the size of a session's context window",
		Instead: "nestbox goes by its own list, which can lack a new model"},
	{Name: "usage_options", Owner: "usage", Doc: "The options of claude that keep a read of the usage small.",
		Patterns: []string{"service_help"}, Documented: true, Found: decl.FoundByHelp, Need: decl.Optional,
		Without: "An option that is not there is left out.",
		Lost:    "all the options that keep a read of the usage small",
		Instead: "the usage is read without those that are missing"},
	{Name: "first_session", Owner: "launch", Doc: "The record of a service that names the session it takes up first.",
		Patterns: []string{"first_session"}, Found: decl.FoundByText, Need: decl.Optional,
		Without: "Messages wait until the user opens their session.",
		Lost:    "a way to choose the session that is open again after a restart",
		Instead: "after a restart a message waits until you open its session"},
	{Name: "command_names", Owner: "versions", Doc: "The names of Claude Code's own commands, for which nestbox claude opens no session.",
		Patterns: []string{"command_names"}, Found: decl.FoundByHelp, Need: decl.Optional,
		Without: "The built-in list holds.",
		Lost:    "a list of its commands",
		Instead: "nestbox claude goes by its own list; for a command that is not in it, run claude itself"},
	{Name: "plugin_by_hand", Owner: "changes", Doc: "The commands and keys by which a plugin of a local marketplace is added to the sessions a person opens.",
		Patterns: []string{"plugin_help"}, Documented: true, Found: decl.FoundByHelp, Need: decl.Optional,
		Without: "The setting plugin.by_hand cannot be turned on.",
		Lost:    "the commands that add a plugin",
		Instead: "plugin.by_hand cannot be turned on"},
	{Name: "own_service", Owner: "online", Doc: "Whether Claude Code can install a service of its own, which runs beside nestbox's.",
		Patterns: []string{"daemon_help"}, Found: decl.FoundByHelp, Need: decl.Optional,
		Without: "A service of Claude Code's own is told by its process alone.",
		Lost:    "a way to tell whether it can run a service of its own",
		Instead: "one is noticed only while it runs", Awaited: true},
	{Name: "service_plugin", Owner: "plugin", Doc: "Nestbox's plugin, loaded into the sessions of a service from the folder that a variable names.",
		Documented: true, Found: decl.FoundByTrial, Need: decl.Required,
		Without: "The version is not used, as its first service shows; one that shows it only later, with no other to go back to, stays in use.",
		Lost:    "nestbox's plugin in its sessions",
		Instead: "nestbox does not see when a session works, and its tools are missing there"},
	{Name: "status_lines", Owner: "online", Doc: "The lines in which a service says whether it is connected.",
		Patterns: []string{"status_connected", "status_reconnecting", "status_reconnected", "status_gave_up"}, Found: decl.FoundByTrial, Need: decl.Optional,
		Without: "The debug log alone tells whether a service is online.",
		Lost:    "the lines in which a service says that it is connected",
		Instead: "whether a folder is online is read from its debug log"},
	{Name: "debug_log", Owner: "online", Doc: "The lines of the debug logs about the registration, the heartbeats and the connection.",
		Patterns: []string{"debug_line", "bridge_registered", "bridge_watch", "session_heartbeat_sent", "stream_connected"}, Found: decl.FoundByTrial, Need: decl.Optional,
		Without: "The status lines alone tell whether a service is online.",
		Lost:    "the lines of its debug log about the connection",
		Instead: "whether a folder is online is read from what its service prints; a session that has lost its own connection is not noticed"},
	{Name: "hook_lines", Owner: "plugin", Doc: "The lines of a session's debug log about the hooks that ran.",
		Patterns: []string{"hook_ended"}, Found: decl.FoundByTrial, Need: decl.Optional,
		Without: "The hook program's own signals and its self-test tell whether it runs.",
		Lost:    "the lines of a session's debug log about the hooks",
		Instead: "a hook of nestbox's that fails in a session is noticed only by its self-test"},
	{Name: "session_end_lines", Owner: "sessions", Doc: "The line of a service's log that a session's process ended, which names the session.",
		Patterns: []string{"session_process_ended"}, Found: decl.FoundByUse, Need: decl.Optional,
		Without: "The failure of a session that could not open names no session.",
		Lost:    "the name of a session that ended in its log",
		Instead: "when a session cannot open, nestbox does not say which one"},
	{Name: "session_record", Owner: "sessions", Doc: "The record of a session that runs, with its state and its socket.",
		Patterns: []string{"open_session_record"}, Found: decl.FoundByUse, Need: decl.Optional,
		Without: "The hooks tell the state, and no turn is started.",
		Lost:    "the record of a session that runs",
		Instead: "messages start no turn by themselves; they come in when you next write in the session"},
	{Name: "background_session", Owner: "launch", Doc: "A session that a program opens in the background with Remote Control, and stops.",
		Patterns: []string{"service_help", "opened_job"}, Found: decl.FoundByHelp, Need: decl.Optional,
		Without: "Nestbox opens no session by itself.",
		Lost:    "a way to open a session in the background",
		Instead: "nestbox opens no session by itself"},
	{Name: "transcript", Owner: "sessions", Doc: "The fields read of a session's transcript.",
		Patterns: []string{"transcript_record"}, Found: decl.FoundByUse, Need: decl.Optional,
		Without: "The context, the titles and the tokens are unknown.",
		Lost:    "transcripts in a form that nestbox reads",
		Instead: "the context, the titles and the tokens of sessions are not known"},
	{Name: "usage_request", Owner: "usage", Doc: "The usage, asked for without a turn.",
		Patterns: []string{"usage_answer"}, Found: decl.FoundByUse, Need: decl.Optional, Varies: true,
		Without: "A read of the usage is unreadable and is tried at the next time.",
		Lost:    "the usage in a form that nestbox reads",
		Instead: "nestbox usage has no new figures; /usage in a session shows them"},
	{Name: "model_prices", Owner: "usage", Doc: "Claude Code's own prices of the models.",
		Patterns: []string{"model_prices"}, Found: decl.FoundByUse, Need: decl.Optional, Varies: true,
		Without: "No cost is given.",
		Lost:    "the prices of the models in a form that nestbox reads",
		Instead: "tokens are counted without their cost"},
	{Name: "session_line", Owner: "inbox", Doc: "A line on a session's socket that starts a turn.",
		Patterns: []string{"prompt_line"}, Found: decl.FoundByUse, Need: decl.Optional, Varies: true, ByFolders: true,
		Without: "Messages wait for the user's next turn.",
		Lost:    "a way for nestbox to start a turn in a session",
		Instead: "messages come in when you next write in the session"},
	{Name: "session_wake", Owner: "inbox", Doc: "A hook that runs beside a session and starts a turn there when it ends.",
		Patterns: []string{"hook_feedback"}, Found: decl.FoundByUse, Need: decl.Optional, Varies: true, ByFolders: true,
		Without: "Nestbox writes a line to the session in its place, which the app shows.",
		Lost:    "a way for nestbox to start a turn in a session without a line that you see",
		Instead: "a line of nestbox's stands in the session before such a turn"},
	{Name: "user_question", Owner: "inbox", Doc: "The box in which a session asks the user, and its answer.",
		Found: decl.FoundByUse, Need: decl.Optional, Varies: true, ByFolders: true,
		Without: "The message waits for the user's next turn.",
		Lost:    "the box in which a session asks you about waiting messages",
		Instead: "they come in when you next write in the session"},
}

// Of is the capability of that name; false for none.
func Of(name string) (decl.Capability, bool) {
	i := slices.IndexFunc(Capabilities, func(c decl.Capability) bool { return c.Name == name })
	if i < 0 {
		return decl.Capability{}, false
	}
	return Capabilities[i], true
}

// Needed are those of Capabilities without which a version cannot be used, or
// not while a setting needs them.
func Needed() []decl.Capability {
	return slices.DeleteFunc(OfExecutable(), func(c decl.Capability) bool { return c.Need == decl.Optional })
}

// OfExecutable are those of Capabilities that the executable alone tells.
func OfExecutable() []decl.Capability {
	return slices.DeleteFunc(slices.Clone(Capabilities), func(c decl.Capability) bool { return !c.Found.OfExecutable() })
}

// Result is whether a version has a capability.
type Result string

const (
	Yes Result = "yes"
	No  Result = "no"
	// Unknown is no verdict: nothing could tell (Finding.By is empty then), or
	// what answered could not, as a status without a login cannot of its end.
	Unknown Result = "unknown"
)

// Finding is what was found out of one capability of a version.
type Finding struct {
	Capability string
	Result     Result
	// By is what told it; empty when nothing did, since a command gave no answer
	// or the program file could not be read. It is worth another look then.
	By decl.FoundBy
	// Detail is the list that was read on the way: the options, the modes or the
	// commands; of what several folders tell, those that failed since the last
	// success.
	Detail []string
	// Try, of a No that several folders tell (decl.Capability.ByFolders), says
	// whether one use on the host may try it all the same now, and takes that try:
	// the next one is a day later. Nil for any other.
	Try func() bool
	// Tried is when it was last tried, or found missing.
	Tried time.Time
}

// Once is p with each short command that answered run a single time, for a
// verification that Find follows.
func Once(p Program) Program { return &once{Program: p, said: map[string]claudecli.Printed{}} }

type once struct {
	Program
	said map[string]claudecli.Printed
}

func (o *once) Short(ctx context.Context, args ...string) (claudecli.Printed, error) {
	key := strings.Join(args, "\x00")
	if r, ok := o.said[key]; ok {
		return r, nil
	}
	r, err := o.Program.Short(ctx, args...)
	if err == nil {
		o.said[key] = r
	}
	return r, err
}

// Find finds out which of these capabilities (OfExecutable, or some of them) the
// executable exe of version v has, one finding for each, without opening a session or spending usage. It judges
// nothing: what cannot be told is Unknown. Its one error is that ctx ended.
func Find(ctx context.Context, p Program, exe string, v claudecli.Version, of []decl.Capability) ([]Finding, error) {
	f := &finder{ctx: ctx, p: Once(p), exe: exe, version: v}
	out := make([]Finding, len(of))
	for i, c := range of {
		r := finders[c.Found](f, c)
		if r.Result != Unknown || r.answered {
			out[i].By = c.Found
		}
		out[i].Capability, out[i].Result, out[i].Detail = c.Name, r.Result, r.detail
	}
	return out, ctx.Err()
}

// finder asks one executable.
type finder struct {
	ctx     context.Context
	p       Program
	exe     string
	version claudecli.Version
	texts   map[string]bool // of the texts looked for, whether the program file holds it; nil before
	unread  bool            // and that it could not be read
}

// found is what a finder says of one capability. answered: the executable gave
// its answer, whatever the result.
type found struct {
	Result
	detail   []string
	answered bool
}

var finders = map[decl.FoundBy]func(*finder, decl.Capability) found{
	decl.FoundByVersion: (*finder).byVersion,
	decl.FoundByHelp:    (*finder).byHelp,
	decl.FoundByAnswer:  (*finder).byAnswer,
	decl.FoundByText:    (*finder).byText,
}

func yesIf(ok bool) Result {
	if ok {
		return Yes
	}
	return No
}

func (f *finder) byVersion(c decl.Capability) found {
	since, err := claudecli.ParseVersion(c.Since)
	if err != nil {
		return found{Result: Unknown}
	}
	return found{Result: yesIf(!f.version.Less(since))}
}

// helps are, for each capability that a help tells, the command that prints it,
// and whether the help has the capability, with the list read for it.
var helps = map[string]struct {
	args []string
	has  func(claudetext.Help) (bool, []string)
}{
	"own_service": {[]string{"daemon", "--help"}, func(h claudetext.Help) (bool, []string) {
		return h.ServiceInstall, nil
	}},
	"plugin_by_hand": {[]string{"plugin", "--help"}, func(h claudetext.Help) (bool, []string) {
		return h.Plugins, nil
	}},
	"start_options": {remoteControlHelp, func(h claudetext.Help) (bool, []string) {
		return len(h.Missing(ServiceOptions)) == 0, h.Options()
	}},
	"permission_mode": {remoteControlHelp, func(h claudetext.Help) (bool, []string) {
		return hasModes(h), h.PermissionModes
	}},
	"usage_options": {[]string{"--help"}, func(h claudetext.Help) (bool, []string) {
		return len(h.Missing(usageOptions())) == 0, h.Options()
	}},
	"background_session": {[]string{"--help"}, func(h claudetext.Help) (bool, []string) {
		return len(h.Missing(claudecli.BackgroundOptions)) == 0 && slices.Contains(h.Commands, claudecli.StopCommand), nil
	}},
	"command_names": {[]string{"--help"}, func(h claudetext.Help) (bool, []string) {
		return len(h.Commands) > 0, h.Commands
	}},
}

// notInHelp is the option of a usage read that every version takes and no help
// names (2.1.339 to 2.1.358), so its absence there says nothing.
const notInHelp = "--max-turns"

func usageOptions() []string {
	return slices.DeleteFunc(slices.Clone(claudecli.UsageFlags), func(o string) bool {
		return !strings.HasPrefix(o, "-") || o == notInHelp
	})
}

func (f *finder) byHelp(c decl.Capability) found {
	of := helps[c.Name]
	res, err := f.p.Short(f.ctx, of.args...)
	if err != nil {
		return found{Result: Unknown}
	}
	h := parseHelp(res)
	has, list := of.has(h)
	if !has && !isHelp(res, h) {
		return found{Result: Unknown} // an error in the place of the help
	}
	return found{Result: yesIf(has), detail: list}
}

// answers are, for each capability that an answer tells, how it does.
var answers = map[string]func(*finder) found{
	"login_state":      (*finder).loginState,
	"login_end":        ofAccount(func(_ *finder, l claudetext.Login) found { return ofAnswer(l.HasEnds) }),
	"login_end_early":  ofAccount((*finder).loginEndEarly),
	"account_identity": ofAccount(func(_ *finder, l claudetext.Login) found { return ofAnswer(l.HasAccount) }),
	"trust_query":      (*finder).trustQuery,
}

func (f *finder) byAnswer(c decl.Capability) found { return answers[c.Name](f) }

func (f *finder) loginState() found {
	res, err := f.p.Short(f.ctx, loginStatus...)
	if err != nil || res.Code != 0 && res.Code != 1 {
		return found{Result: Unknown}
	}
	l, err := claudetext.ParseLogin(res.Stdout)
	switch {
	case errors.Is(err, claudetext.ErrNoLoggedIn):
		return found{Result: No}
	case err != nil:
		return found{Result: Unknown} // an error in the place of the answer
	case !l.LoggedIn && !l.HasMethod:
		return found{Result: Unknown, answered: true}
	}
	return found{Result: yesIf(l.HasMethod)}
}

// ofAccount is the finder of what a status says only of a login with an account
// of claude.ai; without one the answer tells nothing of it.
func ofAccount(find func(*finder, claudetext.Login) found) func(*finder) found {
	return func(f *finder) found {
		res, err := f.p.Short(f.ctx, loginStatus...)
		if err != nil || res.Code != 0 && res.Code != 1 {
			return found{Result: Unknown}
		}
		l, err := claudetext.ParseLogin(res.Stdout)
		if err != nil {
			return found{Result: Unknown}
		}
		if !l.LoggedIn || l.Method != claudetext.MethodClaudeAI {
			return found{Result: Unknown, answered: true}
		}
		return find(f, l)
	}
}

// ofAnswer is the result of an answer that came.
func ofAnswer(h claudetext.Has) found {
	if h == claudetext.HasUntold {
		return found{Result: Unknown, answered: true}
	}
	return found{Result: yesIf(h == claudetext.HasIt)}
}

func (f *finder) loginEndEarly(l claudetext.Login) found {
	res, err := f.p.Short(f.ctx, "auth", "status", "--text")
	if err != nil || res.Code != 0 || !claudetext.IsLoginText(res.Stdout) {
		return found{Result: Unknown}
	}
	return ofAnswer(claudetext.HasEarlyEnd(res.Stdout, l.Ends != nil, time.Local))
}

// trustQuery asks in the executable's own folder: that an answer comes is all
// that counts. A version without the command refuses its options.
func (f *finder) trustQuery() found {
	res, err := f.p.Short(f.ctx, claudecli.TrustQuestion...)
	if err != nil {
		return found{Result: Unknown}
	}
	_, err = claudetext.ParseTrust(res.Stdout)
	switch {
	case res.Code == 0 && err == nil:
		return found{Result: Yes}
	case res.Code == 0 && errors.Is(err, claudetext.ErrTrustForm), res.Code != 0 && claudetext.OptionRefused(res.Stderr):
		return found{Result: No}
	}
	return found{Result: Unknown}
}

// texts are, for each capability that a text of the program file tells, that
// text.
var texts = map[string]string{
	"keep_environment": claudetext.KeepEnvironment,
	"consent_key":      claudetext.ConsentKey,
	"first_session":    claudetext.HostPointer,
}

// byText reads the program file once for all the texts.
func (f *finder) byText(c decl.Capability) found {
	if f.texts == nil {
		f.texts = map[string]bool{}
		want := slices.Sorted(maps.Values(texts))
		held, err := HoldsTexts(f.ctx, f.exe, want...)
		f.unread = err != nil
		for i := range held {
			f.texts[want[i]] = held[i]
		}
	}
	if f.unread {
		return found{Result: Unknown}
	}
	return found{Result: yesIf(f.texts[texts[c.Name]])}
}
