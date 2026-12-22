// Package cli is the nestbox command line as a client of the warden: it
// reads the commands the modules declare, sends each command's operation
// over the local socket, prints the reply as text or as JSON, and ends with
// the exit code of the reply's error. It also does the command line's side
// of confirming a change with a yes at a real terminal. It knows no
// command of its own but help; a module's command is declared, never listed
// here.
package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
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
	// KeysMode makes the terminal hand over each key as it is pressed, for a
	// menu, and gives the call that puts it back; nil, or an error: this
	// terminal cannot show a menu.
	KeysMode func() (restore func(), err error)
	// OutDir is where diag bundle writes its archive; empty: the current
	// folder.
	OutDir string
	// Out and Err say how standard output and standard error are laid out
	// (styled for a person's terminal, else plain); the zero value is plain.
	Out, Err textfmt.Stream
}

// RealTerminal says whether a command's input and output are both a
// terminal: a person's window, not a pipe, a file or a script's output.
func RealTerminal(in io.Reader, out io.Writer) bool {
	i, ok1 := in.(*os.File)
	o, ok2 := out.(*os.File)
	return ok1 && ok2 && proc.IsTerminal(i.Fd()) && proc.IsTerminal(o.Fd())
}

// run is one run of the command line.
type run struct {
	env  Env
	t    *table
	cid  string
	json bool
	// out and errOut are the renderers of standard output and standard
	// error; every line a command prints goes through one of them.
	out, errOut *textfmt.Out
	// quiet is -q, fields the members --fields names and limit the --limit
	// given (-1: none), the options a list takes.
	quiet  bool
	fields []string
	limit  int
	// plain is set for a list whose default cut does not apply: it has
	// options that make it a growing list, and none was given.
	plain bool
	// filtered is set when an option other than the shared output and list
	// options was given: an empty list then means nothing matches.
	filtered bool
	zone     *time.Location
	// cmd is the command being run.
	cmd  command
	in   *bufio.Reader // what is typed at the questions of one command
	sig  <-chan os.Signal
	stop func()
}

// Run runs the command named by args (the words after nestbox) and returns
// the exit code.
func Run(env Env, args []string) int {
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	if env.Clock == nil {
		env.Clock = clock.Real()
	}
	r := &run{env: env, t: newTable(env.Decls), zone: env.Zone, limit: -1, cid: logx.NewCID(env.Clock.Now())}
	r.out, r.errOut = streams(env, args)
	r.out.SetHints(r.errOut)
	if r.zone == nil {
		r.zone = time.Local
	}
	defer func() {
		if r.stop != nil {
			r.stop()
		}
	}()
	return r.dispatch(args)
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

// errf prints an error: one line on standard error, "error: <sentence>".
func (r *run) errf(format string, a ...any) { r.errOut.Diagnostic("error", fmt.Sprintf(format, a...)) }

// note prints a line of standard error that is not an error: a cut list's
// count, the usage line that follows a usage error.
func (r *run) note(format string, a ...any) { r.errOut.Line(0, 0, fmt.Sprintf(format, a...)) }

// prose is where a command's own words go: standard output, or standard
// error when standard output carries JSON.
func (r *run) prose() *textfmt.Out {
	if r.json {
		return r.errOut
	}
	return r.out
}

func (r *run) say(format string, a ...any) { r.prose().Line(0, 0, fmt.Sprintf(format, a...)) }

// usage reports a command line that cannot be run as written: its error
// line says what is wrong, and its one Usage: line, the form of the command
// (or of every command when none was found), is what to do.
func (r *run) usage(c *command, format string, a ...any) int {
	form := "nestbox <command> [options]"
	if c != nil {
		form = c.Synopsis
	}
	return r.usageError(fmt.Sprintf(format, a...), form)
}

// usageError prints a usage error: the error line and the Usage: line, or
// with --json the error object carrying both.
func (r *run) usageError(what, form string) int {
	what = withoutHint(what)
	if r.json {
		return r.printError(&api.Error{Code: api.CodeBadArgs, Message: what, Exit: api.ExitUsage, Usage: shownForm(form)})
	}
	r.errf("%s", what)
	r.note("Usage: %s", shownForm(form))
	return api.ExitUsage
}

// withoutHint is an error's sentence without a last part that says what to
// run: a usage error's what-to-do part is its Usage: line.
func withoutHint(s string) string {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	if i := strings.LastIndex(s, "; "); i >= 0 && textfmt.EndsInHint(s[i:]) {
		return s[:i]
	}
	return s
}

func (r *run) dispatch(args []string) int {
	// --plain and --json may come before the command word; they are read
	// with the command's own options.
	lead := 0
	for lead < len(args) && (args[lead] == "--plain" || args[lead] == "--json") && lead+1 < len(args) {
		lead++
	}
	if lead > 0 {
		shared := slices.Clone(args[:lead])
		args = args[lead:]
		return r.dispatchWith(args, shared)
	}
	return r.dispatchWith(args, nil)
}

func (r *run) dispatchWith(args, shared []string) int {
	words := 0
	for words < len(args) && !strings.HasPrefix(args[words], "-") {
		words++
	}
	if len(args) == 0 {
		return r.help(nil)
	}
	if f, ok := movedTo(args); ok {
		r.json = slices.Contains(args, "--json") || slices.Contains(shared, "--json")
		return r.removed(f)
	}
	c, rest, ok := r.t.find(args)
	if !ok {
		switch {
		case args[0] == "help" || args[0] == "-h" || args[0] == "--help":
			return r.help(args[1:])
		case words > 0:
			// A command line that names no command still answers in the form asked for.
			r.json = slices.Contains(args, "--json") || slices.Contains(shared, "--json")
			if x := r.installed(args[0]); x != nil {
				return r.dispatchExtension(x, args, shared)
			}
			if group := r.t.under(args[:words]); len(group) > 0 {
				return r.groupUsage(args[:words], group)
			}
			return r.usage(nil, "unknown command %q", strings.Join(args[:words], " "))
		}
		r.json = slices.Contains(args, "--json") || slices.Contains(shared, "--json")
		return r.usage(nil, "unknown option %q", args[0])
	}
	if c.PassArgs {
		// What follows the command is another program's; nestbox's own answer,
		// when it does not start that, follows the options before the word.
		r.json = slices.Contains(shared, "--json")
		if len(rest) == 0 || rest[0] != "--help" && rest[0] != "-h" {
			r.cmd = c
			return runClaude(r, rest)
		}
		rest = rest[:1]
	}
	return r.runCommand(c, append(shared, rest...))
}

// removed answers a command form that no longer exists: the error and the
// Usage: line of the new form.
func (r *run) removed(f Removed) int {
	return r.usageError(fmt.Sprintf("%q is no longer a command", f.old()), f.Now)
}

// groupUsage answers a group word alone with the forms of its commands.
func (r *run) groupUsage(words []string, group []command) int {
	forms := make([]string, len(group))
	for i, c := range group {
		forms[i] = c.Synopsis
	}
	return r.usageError(fmt.Sprintf("%q needs a command", strings.Join(words, " ")), strings.Join(forms, "; "))
}

// parsed is a command's command line read into its parts.
type parsed struct {
	flags map[string][]string
	args  []string
	help  bool
}

func (r *run) parse(c command, rest []string) (parsed, error) {
	p := parsed{flags: map[string][]string{}}
	byName := map[string]decl.Flag{}
	for _, f := range c.Flags {
		byName[f.Name] = f
	}
	// value reads the value of an option written --name value or --name=value.
	value := func(i *int, name, val string, has bool, placeholder string) (string, error) {
		switch {
		case has:
			return val, nil
		case *i+1 < len(rest):
			*i++
			return rest[*i], nil
		}
		return "", fmt.Errorf("option --%s needs a value: --%s <%s>", name, name, placeholder)
	}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		name, val, has := "", "", false
		if strings.HasPrefix(a, "--") && len(a) > 2 {
			name, val, has = strings.Cut(a[2:], "=")
		}
		switch {
		case a == "--":
			p.args = append(p.args, rest[i+1:]...)
			return p, nil
		case a == "-h" || a == "--help":
			p.help = true
		case a == "--json":
			r.json = true
		case a == "--plain":
			// read before the command is found, by streams
		case a == "-q" && c.List != nil:
			r.quiet = true
		case name == "fields" && takesFields(c.Command):
			v, err := value(&i, name, val, has, "a,b,c")
			if err != nil {
				return p, err
			}
			r.fields = strings.Split(v, ",")
		case name == "limit" && c.List != nil && c.List.Limit > 0:
			v, err := value(&i, name, val, has, "n")
			if err != nil {
				return p, err
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return p, fmt.Errorf("option --limit: %q is not a whole number, 0 or more (0 for no cap)", v)
			}
			r.limit = n
		case len(a) == 2 && a[0] == '-' && a[1] != '-' && shortFlag(c, a[1:]) != nil:
			p.flags[a[1:]] = append(p.flags[a[1:]], "")
		case name != "":
			f, ok := byName[name]
			if !ok || f.Short {
				return p, fmt.Errorf("unknown option --%s", name)
			}
			switch {
			case f.Value == "" && has:
				return p, fmt.Errorf("option --%s takes no value", name)
			case f.Value == "":
				p.flags[name] = append(p.flags[name], "")
			default:
				v, err := value(&i, name, val, has, f.Value)
				if err != nil {
					return p, err
				}
				p.flags[name] = append(p.flags[name], v)
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			return p, fmt.Errorf("unknown option %s", a)
		default:
			p.args = append(p.args, a)
		}
	}
	return p, nil
}

// shortFlag finds the one-letter option of a command.
func shortFlag(c command, letter string) *decl.Flag {
	for i := range c.Flags {
		if c.Flags[i].Short && c.Flags[i].Name == letter {
			return &c.Flags[i]
		}
	}
	return nil
}

// request chooses the operation of a command and builds its arguments from
// the command line: a switch or a flag that names an operation (update
// --now, operation update_now) goes to that operation; other flags and the
// arguments of the synopsis fill the operation's arguments by their names.
func (r *run) request(c command, p parsed) (decl.Op, any, error) {
	op := r.t.ops[c.Op]
	chosen := ""
	for name := range p.flags {
		if _, ok := r.t.ops[c.Op+"_"+jsonName(name)]; ok {
			if chosen != "" {
				return op, nil, fmt.Errorf("options --%s and --%s cannot be used together", chosen, name)
			}
			chosen = name
		}
	}
	if chosen != "" {
		op = r.t.ops[c.Op+"_"+jsonName(chosen)]
	}
	have := fieldsOf(op.Args)
	vals := map[string]any{}
	put := func(f field, texts []string, slice bool) error {
		if slice || f.typ.Kind() == reflect.Slice && f.typ != rawType {
			vals[f.name] = append([]string(nil), texts...)
			return nil
		}
		v, err := value(f, texts[len(texts)-1])
		if err != nil {
			return err
		}
		vals[f.name] = v
		return nil
	}
	for name, texts := range p.flags {
		f, ok := have[argName(c, name)]
		if !ok {
			if name == chosen {
				continue
			}
			return op, nil, fmt.Errorf("this nestbox does not serve option --%s", name)
		}
		if flagValue(c, name) == "" {
			vals[f.name] = true
			continue
		}
		if err := put(f, texts, false); err != nil {
			return op, nil, fmt.Errorf("option --%s: %v", name, err)
		}
	}
	if r.json && c.JSONArg != "" {
		if _, ok := have[c.JSONArg]; ok {
			vals[c.JSONArg] = true
		}
	}
	if c.List != nil && c.List.LimitArg {
		if _, ok := have["limit"]; ok {
			if n := r.cut(c.List); n > 0 {
				vals["limit"] = n
			}
		}
	}
	args := p.args
	for _, ps := range c.pos {
		if len(args) == 0 {
			if ps.optional {
				continue
			}
			return op, nil, fmt.Errorf("missing <%s>", ps.name)
		}
		f, ok := have[posField(c, ps.name)]
		if !ok {
			return op, nil, fmt.Errorf("this nestbox does not serve <%s> for %s", ps.name, c.Name)
		}
		if ps.rest {
			if err := put(f, args, true); err != nil {
				return op, nil, err
			}
			args = nil
			break
		}
		if err := put(f, args[:1], false); err != nil {
			return op, nil, fmt.Errorf("<%s>: %v", ps.name, err)
		}
		args = args[1:]
	}
	if len(args) > 0 {
		return op, nil, fmt.Errorf("unexpected argument %q", args[0])
	}
	if len(vals) == 0 {
		return op, nil, nil
	}
	return op, vals, nil
}

// posField is the member of an operation's arguments a positional argument
// fills: the one its declaration names, else its own name.
func posField(c command, name string) string {
	if f, ok := c.ArgFields[name]; ok {
		return f
	}
	return jsonName(name)
}

// argName is the member of an operation's arguments an option fills: the one
// its declaration names, else its own name with dashes read as underscores.
func argName(c command, name string) string {
	for _, f := range c.Flags {
		if f.Name == name && f.Field != "" {
			return f.Field
		}
	}
	return jsonName(name)
}

func flagValue(c command, name string) string {
	for _, f := range c.Flags {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

func (r *run) runCommand(c command, rest []string) int {
	r.cmd = c
	p, err := r.parse(c, rest)
	if err != nil {
		// The error is the JSON error object when --json is among the words,
		// also when the parse stopped before it.
		r.json = r.json || slices.Contains(rest, "--json")
		return r.usage(&c, "%v", err)
	}
	if p.help {
		return r.commandHelp(c)
	}
	if c.List != nil && len(c.List.CutWith) > 0 {
		r.plain = !slices.ContainsFunc(c.List.CutWith, func(w string) bool { _, ok := p.flags[w]; return ok })
	}
	for name := range p.flags {
		if !slices.Contains(listOptions, name) {
			r.filtered = true
		}
	}
	if len(r.fields) > 0 && !r.json {
		return r.usage(&c, "--fields goes with --json")
	}
	if r.quiet && r.json {
		return r.usage(&c, "-q and --json cannot be used together")
	}
	if c.ext == nil && len(c.pos) == 0 && len(p.args) > 0 {
		if f, ok := movedArg(c.Name); ok {
			return r.removed(f)
		}
		if _, local := locals[c.Name]; !local {
			return r.usage(&c, "unknown command %q", c.Name+" "+p.args[0])
		}
	}
	if c.ext != nil {
		return r.runExtension(c, p)
	}
	if h, ok := locals[c.Name]; ok {
		return h(r, c, p)
	}
	if c.Op == "" {
		if c.List != nil {
			return r.showList(c, declaredKeys(r.env.Decls))
		}
		if r.json {
			return r.printJSON(declaredKeys(r.env.Decls))
		}
		if c.Render == nil {
			return 0
		}
		if err := c.Render(declaredKeys(r.env.Decls), r.out); err != nil {
			r.errf("%v", err)
			return api.ExitError
		}
		return 0
	}
	op, args, err := r.request(c, p)
	if err != nil {
		return r.usage(&c, "%v", err)
	}
	if c.Kind == decl.CommandConfirm && op.Name == opConfirm {
		return r.confirmCommand(c, p.args[0])
	}
	if c.Waiting != "" && r.errOut.Styled() {
		r.errOut.Line(0, 0, c.Waiting)
	}
	resp, err := r.call(op.Name, args)
	if err != nil {
		return r.callFailed(err)
	}
	r.notices(resp)
	if !resp.OK {
		return r.refused(resp)
	}
	if c.Kind == decl.CommandAction && !r.json {
		var f codeFollowUp
		if json.Unmarshal(resp.Data, &f) == nil && f.CodeOp != "" {
			return r.codeFollow(c, op, resp.Data, f)
		}
	}
	// An option that selects a change operation (settings set) makes the
	// command a change.
	if c.Kind == decl.CommandChange || op.Name != c.Op && op.Kind == decl.Change {
		var pr proposed
		if json.Unmarshal(resp.Data, &pr) == nil && pr.ID != "" {
			switch {
			case pr.NeedsConfirm:
				return r.created(pr)
			case !r.json:
				return r.appliedAtOnce(pr)
			}
		}
	}
	return r.show(c, op, resp.Data)
}

// call sends one operation. A request that was surely not sent is sent once
// more on a new connection.
func (r *run) call(op string, args any) (api.Response, error) {
	req, err := api.NewRequest(op, r.cid, args)
	if err != nil {
		return api.Response{}, err
	}
	req.TTY = r.env.Terminal
	resp, err := r.env.Client.Call(req)
	if errors.Is(err, api.ErrNotSent) {
		resp, err = r.env.Client.Call(req)
	}
	return resp, err
}

// callFailed ends a command whose request got no answer.
func (r *run) callFailed(err error) int {
	var e *api.Error
	if errors.As(err, &e) {
		return r.printError(e)
	}
	return r.printError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
		Message: "The warden did not answer: " + err.Error() + "."})
}

// notices prints the conditions the user must know now, one line each,
// before anything else of the command.
func (r *run) notices(resp api.Response) {
	for _, n := range resp.Notices {
		r.errOut.Diagnostic("warning", n)
	}
}

// refused ends a command the warden answered with an error.
func (r *run) refused(resp api.Response) int {
	if resp.Error == nil {
		return r.printError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The warden answered with an error and gave no reason."})
	}
	return r.printError(resp.Error)
}

// printError prints an error as text on standard error, or as JSON on
// standard output with --json, and returns its exit code.
func (r *run) printError(e *api.Error) int {
	code := e.Exit
	if code < 1 || code > api.ExitNoClaude {
		code = api.ExitError
	}
	if code == api.ExitUsage && e.Usage == "" && r.cmd.Synopsis != "" {
		// A usage error the warden found names the command's form too.
		return r.usageError(e.Error(), r.cmd.Synopsis)
	}
	if r.json {
		// The message is the text the error line carries.
		j := *e
		j.Message = textfmt.DiagnosticText(e.Message)
		b, _ := r.marshal(map[string]*api.Error{"error": &j})
		fmt.Fprintf(r.env.Stdout, "%s\n", b)
		return code
	}
	// A message of several lines, as the reasons of a preparation, keeps
	// them under its first.
	first, rest, _ := strings.Cut(e.Error(), "\n")
	r.errf("%s", first)
	for line := range strings.SplitSeq(rest, "\n") {
		if text := strings.TrimLeft(line, " "); text != "" {
			n := len(line) - len(text)
			r.errOut.Line(n, n, text)
		}
	}
	if e.Usage != "" {
		r.note("Usage: %s", e.Usage)
	}
	return code
}

// show prints a successful reply: as JSON with --json, else as the
// command's text.
func (r *run) show(c command, op decl.Op, data json.RawMessage) int {
	if c.List != nil {
		return r.showList(c, data)
	}
	if r.json {
		if op.Name == "update" || op.Name == "update_now" {
			data = updateFields(data)
		}
		return r.printJSON(data)
	}
	if text, ok := builtin[op.Name]; ok {
		if err := text(data, r.out, r.zone); err != nil {
			r.errf("The reply could not be read: %v.", err)
			return api.ExitError
		}
		return api.ExitOK
	}
	render := c.Render
	if render == nil {
		render = renderJSON
	}
	if len(data) == 0 {
		data = json.RawMessage("null")
	}
	if err := render(data, r.out); err != nil {
		r.errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	return api.ExitOK
}

// indented says whether JSON is printed indented: only when the output is a
// terminal; to a pipe or a file it is one compact line.
func (r *run) indented() bool {
	if r.env.Terminal {
		return true
	}
	f, ok := r.env.Stdout.(*os.File)
	return ok && proc.IsTerminal(f.Fd())
}

// marshal encodes a value as JSON as the output asks: indented on a terminal.
func (r *run) marshal(v any) ([]byte, error) {
	if r.indented() {
		return json.MarshalIndent(v, "", "  ")
	}
	return json.Marshal(v)
}

// answerSchema is the version of the JSON of an answer that gives none of its
// own. It goes up when a member is taken out or changes its meaning; a new
// member leaves it as it is.
const answerSchema = 1

// printJSON prints data as JSON with its "schema", keeping only the members
// --fields names; no data is an empty object.
func (r *run) printJSON(data json.RawMessage) int {
	if len(data) == 0 {
		data = json.RawMessage("{}")
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		r.errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	if m, ok := v.(map[string]any); ok {
		if _, ok := m["schema"]; !ok {
			m["schema"] = answerSchema
		}
		if len(r.fields) > 0 {
			kept := map[string]any{}
			for _, f := range r.fields {
				if x, ok := m[f]; ok {
					kept[f] = x
				}
			}
			v = kept
		}
	}
	return r.emitJSON(v)
}

// emitJSON prints a value as the JSON of the command's answer.
func (r *run) emitJSON(v any) int {
	b, err := r.marshal(v)
	if err != nil {
		r.errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	fmt.Fprintf(r.env.Stdout, "%s\n", b)
	return api.ExitOK
}

// renderJSON prints a reply as indented JSON: the fallback renderer of a
// command that declares none.
func renderJSON(reply json.RawMessage, out decl.Out) error {
	var v any
	if err := json.Unmarshal(reply, &v); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	out.Verbatim(string(b))
	return nil
}

// appliedAtOnce tells a change that needed no confirmation in one line:
// what is true now, as its kind says it.
func (r *run) appliedAtOnce(p proposed) int {
	if p.State == "applied" {
		r.say("%s", appliedLine(p.Outcome))
		return api.ExitOK
	}
	r.say("%s is %s; run 'nestbox changes show %s' to follow it.", p.ID, p.State, p.ID)
	return api.ExitOK
}

func asError(err error, target **api.Error) bool { return errors.As(err, target) }

// oneLineChange is a change's description as one line, "<change> (<target>)."
// with "; takes effect <when>" where that is not at once, and the description's
// other lines (notes) apart; "" when the description has no change line.
func oneLineChange(desc string) (string, []string) {
	var target, change, timing string
	var notes []string
	for _, l := range strings.Split(strings.TrimRight(desc, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "Change: "):
			change = strings.TrimPrefix(l, "Change: ")
		case strings.HasPrefix(l, "Target: "):
			target = strings.TrimPrefix(l, "Target: ")
		case strings.HasPrefix(l, "Takes effect: "):
			timing = strings.TrimPrefix(l, "Takes effect: ")
		case strings.HasPrefix(l, "Change ") || strings.HasPrefix(l, "Source: "):
		case l != "":
			notes = append(notes, l)
		}
	}
	if change == "" {
		return "", nil
	}
	line := change
	if target != "" {
		line += " (" + target + ")"
	}
	if timing != "" && timing != "now" {
		line += "; takes effect " + timing
	}
	return line + ".", notes
}

// declaredKeys lists the settings keys every module declares, in the order of
// the declarations, for the commands that run without a warden.
func declaredKeys(decls []*decl.Decl) json.RawMessage {
	rows := []decl.KeyRow{}
	for _, d := range decls {
		for _, k := range d.Keys() {
			rows = append(rows, decl.KeyRow{Name: k.Name(), Default: k.Default(), Scope: k.Scope().String(),
				Confirmation: k.Confirm().String(), Effect: k.Effect().String(), Description: k.Doc(), Reserved: k.Reserved()})
		}
	}
	b, _ := json.Marshal(decl.KeysForm{Keys: rows})
	return b
}

// locals are the commands the command line runs itself, reading the data
// location without the warden.
var locals = map[string]func(*run, command, parsed) int{
	"version":       runVersion,
	"install":       runSetup,
	"uninstall":     runSetup,
	"autostart on":  runSetup,
	"autostart off": runSetup,
	"logs":          runLogs,
	"diag perf":     runPerf,
	"diag bundle":   runBundle,

	"extensions":        runExtensions,
	"extensions add":    runExtensionsAdd,
	"extensions update": runExtensionsUpdate,
	"extensions set":    runExtensionsSet,
	"extensions remove": runExtensionsRemove,
	"extensions check":  runExtensionsCheck,
}

// VersionForm is the answer of nestbox version --json. The release's check
// reads its first two members in this order.
type VersionForm struct {
	Version string `json:"version" doc:"the version of the nestbox command"`
	Test    bool   `json:"test" doc:"whether it is a build for tests"`
	// Words let a nestbox that would switch to this one check them against
	// the installed extensions' names first.
	Words []string `json:"words" doc:"the first words of its own commands, the earlier ones included"`
	api.SwitchForm
	Schema int `json:"schema" doc:"the version of this answer's form"`
}

// runVersion prints this program's version, or with --json the version and
// whether this is the tests' own build.
func runVersion(r *run, c command, p parsed) int {
	if len(p.args) > 0 {
		return r.usage(&c, "unexpected argument %q", p.args[0])
	}
	to, done := r.switching()
	if r.json {
		return r.emitJSON(VersionForm{Version: r.env.Version, Test: r.env.TestBuild, Words: r.builtinWords(),
			SwitchForm: api.SwitchForm{SwitchingTo: to, SwitchingDoneAt: done}, Schema: answerSchema})
	}
	line := "nestbox " + r.env.Version
	if to != "" {
		line += " (" + to + " switching, "
		if at, err := time.Parse(time.RFC3339, done); err == nil {
			line += "done about " + at.In(r.zone).Format("15:04") + ")"
		} else {
			line += "waiting for idle folders)"
		}
	}
	r.out.Line(0, 0, line)
	return api.ExitOK
}

// versionAskTimeout is how long the version command waits for the warden to
// say whether a switch is under way.
const versionAskTimeout = time.Second

// switching asks the warden which newer version this host is switching to
// and when that should be done, as update reports them; "" when none, when
// the warden does not answer in time, or when this program is that version.
func (r *run) switching() (to, done string) {
	if r.env.Client == nil || !releases.ValidVersion(r.env.Version) {
		return "", ""
	}
	type answer struct{ To, Done string }
	got := make(chan answer, 1)
	go func() {
		var a answer
		defer func() { got <- a }()
		resp, err := r.call("update", struct{}{})
		if err != nil || !resp.OK {
			return
		}
		var parts map[string]struct {
			To   string `json:"switching_to"`
			Done string `json:"switching_done_at"`
		}
		if json.Unmarshal(updateFields(resp.Data), &parts) == nil {
			a = answer{parts["nestbox"].To, parts["nestbox"].Done}
		}
	}()
	t := r.env.Clock.NewTimer(versionAskTimeout)
	defer t.Stop()
	select {
	case a := <-got:
		if releases.ValidVersion(a.To) && releases.Compare(a.To, r.env.Version) > 0 {
			return a.To, a.Done
		}
	case <-t.C():
	}
	return "", ""
}

// SetupOptions are the options of install and uninstall.
type SetupOptions struct {
	Purge bool   // uninstall --purge
	Entry string // install --entry <path>; "" when not given
	// JSON says the run is --json: the steps write their own lines to
	// standard error and give back their result line instead of printing it.
	JSON bool
}

// runSetup runs install or uninstall through the program's setup steps.
func runSetup(r *run, c command, p parsed) int {
	if len(p.args) > 0 {
		return r.usage(&c, "unexpected argument %q", p.args[0])
	}
	_, purge := p.flags["purge"]
	opts := SetupOptions{Purge: purge}
	if v := p.flags["entry"]; len(v) > 0 {
		if opts.Entry = v[len(v)-1]; opts.Entry == "" {
			return r.usage(&c, "--entry needs a path")
		}
	}
	if r.env.Setup == nil {
		r.errf("%s is not available here.", c.Name)
		return api.ExitError
	}
	opts.JSON = r.json
	if names := extension.Clashes(r.env.Layout, r.builtinWords()); c.Name == "install" && len(names) > 0 {
		return r.printError(&api.Error{Code: "extension_name_clash", Exit: api.ExitError, Message: fmt.Sprintf("nestbox %s has a command "+
			"of its own named %s, which an installed extension is named; run 'nestbox extensions remove %[2]s', then add it again with "+
			"--as <name>, before installing it", r.env.Version, names[0])})
	}
	code, result, err := r.env.Setup(c.Name, opts)
	switch {
	case err != nil && r.json:
		e := api.Error{Code: api.CodeInternal, Exit: code, Message: err.Error()}
		if code == api.ExitNotAllowed {
			e.Code = api.CodeNotAllowed
		}
		return r.printError(&e)
	case err != nil:
		r.errf("%v", err)
	case r.json:
		return r.emitJSON(map[string]string{"message": result})
	}
	return code
}
