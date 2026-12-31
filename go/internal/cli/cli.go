// Package cli is the nestbox command line as a client of the warden: it
// reads the commands the modules declare, sends each command's operation
// over the local socket, prints the reply as text or as JSON, and ends with
// the exit code of the reply's error. It also does the command line's side
// of confirming a change with a yes at a real terminal. It knows no
// command of its own but help; a module's command is declared, never listed
// here.
//
// What every command works with is in console. The commands the command line
// runs itself are in extcmd, logcmd and claudecmd.
package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/apicmd"
	"nestbox/internal/cli/claudecmd"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extcmd"
	"nestbox/internal/cli/logcmd"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/switchlog"
)

// What the program gives a run of the command line, as package console names
// it.
type (
	Env          = console.Env
	Client       = console.Client
	Offline      = console.Offline
	SetupOptions = console.SetupOptions
	InstallForm  = console.InstallForm
)

// Run runs the command named by args (the words after nestbox) and returns
// the exit code.
func Run(env Env, args []string) int {
	r := console.New(env, args)
	defer r.Close()
	r.OwnWords = ownWords(r.Table)
	return dispatch(r, args)
}

func dispatch(r *console.Run, args []string) int {
	// --plain and --json may come before the command word; they are read
	// with the command's own options.
	lead := 0
	for lead < len(args) && (args[lead] == "--plain" || args[lead] == "--json") && lead+1 < len(args) {
		lead++
	}
	if lead > 0 {
		shared := slices.Clone(args[:lead])
		args = args[lead:]
		return dispatchWith(r, args, shared)
	}
	return dispatchWith(r, args, nil)
}

func dispatchWith(r *console.Run, args, shared []string) int {
	words := 0
	for words < len(args) && !strings.HasPrefix(args[words], "-") {
		words++
	}
	if len(args) == 0 {
		return help(r, nil)
	}
	if f, ok := movedTo(args); ok {
		r.JSON = slices.Contains(args, "--json") || slices.Contains(shared, "--json")
		return removed(r, f)
	}
	c, rest, ok := r.Table.Find(args)
	if !ok {
		switch {
		case args[0] == "help" || args[0] == "-h" || args[0] == "--help":
			return help(r, args[1:])
		case words > 0:
			// A command line that names no command still answers in the form asked for.
			r.JSON = slices.Contains(args, "--json") || slices.Contains(shared, "--json")
			if words > 1 && apicmd.Group(args[0]) {
				return apicmd.Unknown(r, args[1])
			}
			if group := r.Table.Under(args[:words]); len(group) > 0 {
				return groupUsage(r, args[:words], group)
			}
			if len(r.Table.Under(args[:1])) > 0 { // a word of nestbox's own is no extension's
				return r.Usage(nil, "unknown command %q", strings.Join(args[:words], " "))
			}
			switch x, e := extcmd.Find(r, args[0]); {
			case e != nil:
				return r.PrintError(extcmd.Unknown(args[0], e))
			case x != nil:
				return dispatchExtension(r, x, args, shared)
			}
			return r.Usage(nil, "unknown command %q", strings.Join(args[:words], " "))
		}
		r.JSON = slices.Contains(args, "--json") || slices.Contains(shared, "--json")
		return r.Usage(nil, "unknown option %q", args[0])
	}
	if c.PassArgs {
		// What follows the command is another program's; nestbox's own answer,
		// when it does not start that, follows the options before the word.
		r.JSON = slices.Contains(shared, "--json")
		if len(rest) == 0 || rest[0] != "--help" && rest[0] != "-h" {
			r.Cmd = c
			return claudecmd.Open(r, rest)
		}
		rest = rest[:1]
	}
	return runCommand(r, c, append(shared, rest...))
}

// removed answers a command form that no longer exists: the error and the
// Usage: line of the new form.
func removed(r *console.Run, f Removed) int {
	return r.UsageError(fmt.Sprintf("%q is no longer a command", f.old()), f.Now)
}

// groupUsage answers a group word alone with the forms of its commands.
func groupUsage(r *console.Run, words []string, group []console.Command) int {
	forms := make([]string, len(group))
	for i, c := range group {
		forms[i] = c.Synopsis
	}
	return r.UsageError(fmt.Sprintf("%q needs a command", strings.Join(words, " ")), strings.Join(forms, "; "))
}

// dispatchExtension runs a command line whose first word is an installed
// extension's name.
func dispatchExtension(r *console.Run, x *extform.Listed, args, shared []string) int {
	all := append(append([]string{}, shared...), args...)
	r.JSON = hasOption(all, "--json")
	if c, rest, ok := r.Table.Find(args); ok {
		r.JSON = false
		return runCommand(r, c, append(shared, rest...))
	}
	if !x.Reads() {
		return extcmd.Problem(r, x)
	}
	if len(args) == 1 || strings.HasPrefix(args[1], "-") {
		for _, a := range args[1:] {
			if a != "-h" && a != "--help" && a != "--json" && a != "--plain" {
				return r.UsageError(fmt.Sprintf("unknown option %s", a), "nestbox "+x.Name+" <command> [options]")
			}
		}
		nounHelp(r, x.Name, r.Table.Under([]string{x.Name}))
		return api.ExitOK
	}
	return r.UsageError(fmt.Sprintf("unknown command %q", x.Name+" "+args[1]), "nestbox "+x.Name+" <command> [options]")
}

func hasOption(args []string, name string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == name {
			return true
		}
	}
	return false
}

// listOptions are the shared options of output and lists, which filter
// nothing.
var listOptions = []string{"json", "verbose", "plain", "fields", "limit", "q", "v", "help", "all"}

func runCommand(r *console.Run, c console.Command, rest []string) int {
	r.Cmd = c
	p, err := parse(r, c, rest)
	if err != nil {
		// The error is the JSON error object when --json is among the words,
		// also when the parse stopped before it.
		r.JSON = r.JSON || slices.Contains(rest, "--json")
		if apicmd.Is(c) && !former(r, c.Name, rest) {
			return apicmd.Wrong(r, c, err)
		}
		return r.Usage(&c, "%v", err)
	}
	if p.Help {
		return commandHelp(r, c)
	}
	if c.List != nil && len(c.List.CutWith) > 0 {
		r.Plain = !slices.ContainsFunc(c.List.CutWith, func(w string) bool { _, ok := p.Flags[w]; return ok })
	}
	for name := range p.Flags {
		if !slices.Contains(listOptions, name) {
			r.Filtered = true
		}
	}
	if len(r.Fields) > 0 && !r.JSON {
		return r.Usage(&c, "--fields goes with --json")
	}
	if r.Verbose && !r.JSON && shortFlag(c, "v") == nil {
		return r.Usage(&c, "--verbose goes with --json")
	}
	if c.JSON != nil && !c.JSONLines {
		r.Verbose = r.Verbose || r.JSON && namesOne(c, p)
		if err := pick(r, c); err != nil {
			return r.Usage(&c, "%v", err)
		}
	}
	if r.Quiet && r.JSON {
		return r.Usage(&c, "-q and --json cannot be used together")
	}
	if c.Ext == nil && len(c.Pos) == 0 && len(p.Args) > 0 {
		if f, ok := movedArg(c.Name); ok {
			return removed(r, f)
		}
		if _, local := locals[c.Name]; !local {
			return r.Usage(&c, "unknown command %q", c.Name+" "+p.Args[0])
		}
	}
	if c.Ext != nil {
		return extcmd.Run(r, c, p)
	}
	if stores(c.Command) {
		switch j, err := switchlog.Risk(r.Env.Layout.SwitchJournal()); {
		case err != nil:
			return r.PrintError(&api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "nothing is changed: " + err.Error()})
		case j != nil:
			return r.PrintError(console.Updating(j))
		}
	}
	if h, ok := locals[c.Name]; ok {
		return h(r, c, p)
	}
	if c.Op == opSetting && len(p.Args) == 0 {
		return settingsMenu(r, c, p)
	}
	if c.Op == "" {
		if c.List != nil {
			return r.ShowList(c, declaredKeys(r.Env.Decls))
		}
		if r.JSON {
			return r.PrintJSON(declaredKeys(r.Env.Decls))
		}
		if c.Render == nil {
			return 0
		}
		if err := c.Render(declaredKeys(r.Env.Decls), r.Out); err != nil {
			r.Errf("%v", err)
			return api.ExitError
		}
		return 0
	}
	op, args, err := request(r, c, p)
	if err != nil {
		return r.Usage(&c, "%v", err)
	}
	if c.Kind == decl.CommandConfirm && op.Name == opConfirm {
		return confirmCommand(r, c, p.Args[0])
	}
	if c.Waiting != "" && r.ErrOut.Styled() {
		r.ErrOut.Line(0, 0, c.Waiting)
	}
	resp, err := r.Call(op.Name, args)
	if err != nil {
		return r.CallFailed(err)
	}
	r.Notices(resp)
	if !resp.OK {
		return r.Refused(resp)
	}
	if c.Kind == decl.CommandAction && !r.JSON {
		var f codeFollowUp
		if json.Unmarshal(resp.Data, &f) == nil && f.CodeOp != "" {
			return codeFollow(r, c, op, resp.Data, f)
		}
	}
	// An option that selects a change operation (settings set) makes the
	// command a change.
	if c.Kind == decl.CommandChange || op.Name != c.Op && op.Kind == decl.Change {
		var pr proposed
		if json.Unmarshal(resp.Data, &pr) == nil && pr.ID != "" {
			pr.raw = resp.Data
			if pr.NeedsConfirm {
				return created(r, pr)
			}
			return appliedAtOnce(r, pr)
		}
	}
	return show(r, c, op, resp.Data)
}

// namesOne says whether a list is asked for one item, which is given whole.
func namesOne(c console.Command, p console.Parsed) bool {
	at := slices.IndexFunc(c.Pos, func(x console.Positional) bool { return x.Name == c.WholeWith })
	return c.WholeWith != "" && at >= 0 && len(p.Args) > at
}

// pick reads what --fields and --verbose ask of an answer whose form is
// documented.
func pick(r *console.Run, c console.Command) error {
	p, err := c.Pick(r.Fields, r.Verbose)
	r.Pick = p
	return err
}

// stores says whether a command writes what nestbox stores without the warden:
// each that does something and has no operation of the warden, but for those
// named here, which take care of a switch themselves or write nothing.
func stores(c decl.Command) bool {
	switch c.Name {
	case "install", "uninstall", "claude":
		return false
	}
	return c.Op == "" && (c.Kind == decl.CommandAction || c.Kind == decl.CommandChange || c.Kind == decl.CommandInstall)
}

// formerOptions are the options of the commands that interface 1 has too, for it alone.
var formerOptions = map[string][]string{"api progress": {"id", "from"}, "api send": {"id", "expires", "person"}}

// contractOptions are those of api send for the contract alone.
var contractOptions = []string{"extension", "source-msg-id", "expires-at", "sender", "group"}

// former says whether a line that could not be read is one of interface 1, by its words.
func former(r *console.Run, command string, line []string) bool {
	now := false
	for i, word := range line {
		name, value, whole := strings.Cut(word, "=")
		if !strings.HasPrefix(name, "--") {
			continue
		}
		if !whole && i+1 < len(line) {
			value = line[i+1]
		}
		switch name = name[2:]; {
		case slices.Contains(formerOptions[command], name), command == "api send" && name == "from" && !strings.Contains(value, ":"):
			return true
		case slices.Contains(contractOptions, name), name == "from":
			now = true
		}
	}
	return command == "api send" && !now && !apicmd.ByContract(r)
}

// apiSend is of the contract, but for an extension of interface 1. That one names itself by
// --from, where one of the contract says whose message it brings in, an address. Without an
// option that tells, a program that nestbox runs is of the interface of its manifest.
func apiSend(r *console.Run, c console.Command, p console.Parsed) int {
	any := func(names ...string) bool {
		return slices.ContainsFunc(names, func(n string) bool { _, ok := p.Flags[n]; return ok })
	}
	from := ""
	if v := p.Flags["from"]; len(v) > 0 {
		from = v[len(v)-1]
	}
	old := any(formerOptions[c.Name]...) || from != "" && !strings.Contains(from, ":")
	now := any(contractOptions...) || strings.Contains(from, ":")
	switch {
	case old && now:
		return r.Usage(&c, "--id, --expires, --person and --from <extension> are of interface 1, --extension, --source-msg-id, --expires-at, --sender, --group and --from <address> of interface 2; they do not go together")
	case now || !old && apicmd.ByContract(r):
		return apicmd.Run(r, c, p)
	}
	return extcmd.APISend(r, c, p)
}

// apiProgress is of the contract, but for an extension of interface 1, which names the
// message by --id and itself by --from.
func apiProgress(r *console.Run, c console.Command, p console.Parsed) int {
	_, id := p.Flags["id"]
	_, from := p.Flags["from"]
	_, message := p.Flags["message-id"]
	_, name := p.Flags["extension"]
	if (id || from) && (message || name) {
		return r.Usage(&c, "--id and --from are of interface 1, --message-id and --extension of interface 2; they do not go together")
	}
	if id || from {
		return extcmd.APIProgress(r, c, p)
	}
	return apicmd.Run(r, c, p)
}

// locals are the commands the command line runs itself, reading the data
// location without the warden.
var locals = map[string]func(*console.Run, console.Command, console.Parsed) int{
	"version":       runVersion,
	"update":        updateRun,
	"install":       runSetup,
	"uninstall":     runSetup,
	"autostart on":  runSetup,
	"autostart off": runSetup,
	"logs":          logcmd.Logs,
	"diag perf":     logcmd.Perf,
	"diag bundle":   logcmd.Bundle,

	"extensions":           extcmd.List,
	"extensions add":       extcmd.Add,
	"extensions available": extcmd.Available,
	"extensions update":    extcmd.Update,
	"extensions set":       extcmd.Set,
	"extensions remove":    extcmd.Remove,
	"extensions check":     extcmd.Check,
	"api send":             apiSend,
	"api people":           extcmd.APIPeople,
	"api progress":         apiProgress,
	"api targets":          apicmd.Run,
	"api config":           apicmd.Run,
	"api ack":              apicmd.Run,
	"api poll":             apicmd.Run,
	"api status-of":        apicmd.Run,
	"api inbox-list":       apicmd.Run,
	"api inbox-read":       apicmd.Run,
	"api inbox-claim":      apicmd.Run,
	"api inbox-mark":       apicmd.Run,
	"api inbox-reassign":   apicmd.Run,
	"api inbox-reply":      apicmd.Run,
	"report":               extcmd.Report,
	"report send":          extcmd.ReportSend,
}

// show prints a successful reply: as JSON with --json, else as the
// command's text.
func show(r *console.Run, c console.Command, op decl.Op, data json.RawMessage) int {
	if c.List != nil {
		return r.ShowList(c, data)
	}
	if r.JSON {
		if (c.JSON == nil || op.Kind == decl.Change) && op.Kind != decl.Query && c.Render != nil {
			// What was done is told by the line a person reads, beside the change or,
			// where the command has no form of its own, the members of the reply.
			var b bytes.Buffer
			if err := c.Render(data, r.Out.Plain(&b)); err == nil {
				return r.Changed(strings.TrimSpace(b.String()), data)
			}
		}
		return r.Answer(c, data)
	}
	data, err := r.ForText(c, data)
	if err != nil {
		r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	if text, ok := builtin[op.Name]; ok {
		if err := text(data, r.Out, r.Zone); err != nil {
			r.Errf("The reply could not be read: %v.", err)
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
	if err := render(data, r.Out); err != nil {
		r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	return api.ExitOK
}
