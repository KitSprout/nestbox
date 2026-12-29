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

// Capabilities are what nestbox relies on in Claude Code and what its
// executable alone tells. Find finds them out, each as finders says.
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
		Without: "The later end of the text form counts, and without that the end is unknown and nobody is reminded."},
	{Name: "login_end_early", Owner: "login", Doc: "The day from which the login can end.",
		Patterns: []string{"login_window"}, Documented: true, Found: decl.FoundByAnswer, Need: decl.Optional,
		Without: "The reminder counts from the later end."},
	{Name: "account_identity", Owner: "login", Doc: "The address and the organization of the login.",
		Patterns: []string{"login_status"}, Found: decl.FoundByAnswer, Need: decl.Optional,
		Without: "The account is unknown and a change of it goes unnoticed."},
	{Name: "account_stop", Owner: "login", Doc: "The line of a service that ends since the host's account changed.",
		Patterns: []string{"needs_person"}, Documented: true, Found: decl.FoundByVersion, Since: "2.1.340", Need: decl.Optional,
		Without: "The read of the login alone finds the change."},
	{Name: "trust_query", Owner: "folders", Doc: "The place where the trust in a folder is recorded.",
		Patterns: []string{"trust_answer"}, Found: decl.FoundByAnswer, Need: decl.Optional,
		Without: "The documented rule decides."},
	{Name: "consent_key", Owner: "setup", Doc: "The consent to Remote Control, written before a service asks for it.",
		Patterns: []string{"consent_key"}, Found: decl.FoundByText, Need: decl.Optional,
		Without: "The service asks, and a person answers once."},
	{Name: "model_window", Owner: "sessions", Doc: "The size of the model's window in what the hooks are given.",
		Patterns: []string{"model_windows"}, Documented: true, Found: decl.FoundByVersion, Since: "2.1.345", Need: decl.Optional,
		Without: "The copied list gives the size."},
	{Name: "usage_options", Owner: "usage", Doc: "The options of claude that keep a read of the usage small.",
		Patterns: []string{"service_help"}, Documented: true, Found: decl.FoundByHelp, Need: decl.Optional,
		Without: "An option that is not there is left out."},
	{Name: "command_names", Owner: "claudever", Doc: "The names of Claude Code's own commands, for which nestbox claude opens no session.",
		Patterns: []string{"command_names"}, Found: decl.FoundByHelp, Need: decl.Optional,
		Without: "The built-in list holds."},
	{Name: "own_service", Owner: "online", Doc: "Whether Claude Code can install a service of its own, which runs beside nestbox's.",
		Patterns: []string{"daemon_help"}, Found: decl.FoundByHelp, Need: decl.Optional,
		Without: "A service of Claude Code's own is told by its process alone."},
}

// Needed are those of Capabilities without which a version cannot be used, or
// not while a setting needs them.
func Needed() []decl.Capability {
	return slices.DeleteFunc(slices.Clone(Capabilities), func(c decl.Capability) bool { return c.Need == decl.Optional })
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
	// commands.
	Detail []string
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

// Find finds out which of these capabilities (Capabilities, or some of them) the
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
	"start_options": {remoteControlHelp, func(h claudetext.Help) (bool, []string) {
		return len(h.Missing(ServiceOptions)) == 0, h.Options()
	}},
	"permission_mode": {remoteControlHelp, func(h claudetext.Help) (bool, []string) {
		return hasModes(h), h.PermissionModes
	}},
	"usage_options": {[]string{"--help"}, func(h claudetext.Help) (bool, []string) {
		return len(h.Missing(usageOptions())) == 0, h.Options()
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
	"login_end":        ofAccount(func(_ *finder, l claudetext.Login) found { return found{Result: yesIf(l.Ends != nil)} }),
	"login_end_early":  ofAccount((*finder).loginEndEarly),
	"account_identity": ofAccount(func(_ *finder, l claudetext.Login) found { return found{Result: yesIf(l.Email != "" && l.OrgID != "")} }),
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

func (f *finder) loginEndEarly(claudetext.Login) found {
	res, err := f.p.Short(f.ctx, "auth", "status", "--text")
	if err != nil || res.Code != 0 || !claudetext.IsLoginText(res.Stdout) {
		return found{Result: Unknown}
	}
	early, _ := claudetext.ParseLoginWindow(string(res.Stdout), time.Local)
	return found{Result: yesIf(early != nil)}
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
