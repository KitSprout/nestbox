package cli

import (
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extcmd"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
)

// aboutNestbox is the line at the head of the program's help.
const aboutNestbox = "nestbox keeps a Claude Code Remote Control service running for each folder you list."

// onTheWeb is the last line of the program's help and of help all.
const onTheWeb = "Every command on the web: https://kitsprout.github.io/nestbox/commands/"

// sharedOptions are the options every command takes.
var sharedOptions = [][2]string{
	{"--json", "machine-readable output"},
	{"--plain", "plain text: no bold, nothing cut or wrapped"},
	{"-h, --help", "usage and examples"},
}

// help prints the everyday commands, the others (all), or one command's
// help; a word that is no command but heads several (diag) lists them.
func help(r *console.Run, args []string) int {
	words := 0
	for words < len(args) && !strings.HasPrefix(args[words], "-") {
		words++
	}
	if words == 0 {
		everyday(r)
		return api.ExitOK
	}
	asked := args[:words]
	if len(asked) == 1 && asked[0] == "all" {
		allList(r)
		return api.ExitOK
	}
	if _, _, own := r.Table.Find(asked); !own && len(r.Table.Under(asked[:1])) == 0 {
		switch x, e := extcmd.Find(r, asked[0]); {
		case e != nil:
			return r.PrintError(extcmd.Unknown(asked[0], e))
		case x != nil && !x.Reads():
			return extcmd.Problem(r, x)
		}
	}
	if c, rest, ok := r.Table.Find(asked); ok && len(rest) == 0 {
		return commandHelp(r, c)
	}
	if group := r.Table.Under(asked); len(group) > 0 {
		nounHelp(r, strings.Join(asked, " "), group)
		return api.ExitOK
	}
	return r.Usage(nil, "no help for %q", strings.Join(asked, " "))
}

// aboutNoun is the sentence that says what a noun's commands are about: the
// help of the command that bears the noun's name, else of its first command.
func aboutNoun(r *console.Run, name string, group []console.Command) string {
	if a := r.Table.About[name]; a != "" {
		return a
	}
	for _, c := range group {
		if c.Name == name {
			return firstSentence(c.Help)
		}
	}
	return firstSentence(group[0].Help)
}

// everydayHelp is the help of the program: the everyday commands, one line
// each. A test holds it to the declared commands.
var everydayHelp = []string{
	aboutNestbox,
	"",
	"Usage: nestbox <command> [options]",
	"",
	"Commands:",
	"  status                      show the host, its folders and what needs attention",
	"  add <path>                  list a folder and start its service",
	"  remove <name>               take a folder off the list",
	"  enable <name>               start a disabled folder's service",
	"  disable <name>              stop a folder's service and keep it listed",
	"  restart <name>              restart a folder's service",
	"  events                      list open events",
	"  events ack <id>             acknowledge an event",
	"  sessions                    list sessions",
	"  changes                     list changes waiting for your answer",
	"  settings                    show settings",
	"  settings set                change settings, in a menu or by key",
}

// everyday prints the help of the program.
func everyday(r *console.Run) {
	for _, l := range everydayHelp {
		if l == "" {
			r.Out.Blank()
			continue
		}
		r.Out.Verbatim(l)
	}
	o := r.Out
	list, known := extcmd.All(r)
	if !known {
		o.Blank()
		o.Verbatim(extensionsLater)
	} else if len(list) > 0 {
		o.Blank()
		o.Verbatim("Extensions:")
		for _, row := range extensionRows(list) {
			o.Verbatim(fmt.Sprintf("  %-26s  %s", row[0], row[1]))
		}
	}
	o.Blank()
	o.Heading("Others, listed by 'nestbox help all':")
	o.Line(2, 2, strings.Join(otherWords(r), ", "))
	o.Blank()
	o.Line(0, 0, "Run 'nestbox help <command>' for more about a command.")
	o.Verbatim(onTheWeb)
}

// extensionsLater stands in the help for the extensions while the warden does not
// say which there are.
const extensionsLater = "Extensions: shown once nestbox runs."

// otherWords are the first words of the commands help all lists, in its
// order, without those the program's help shows already.
func otherWords(r *console.Run) []string {
	var words []string
	for _, c := range others(r) {
		w := c.Words[0]
		if !slices.Contains(everydayNames, w) && !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	return words
}

// others are the commands outside the program's help, in the order of help all.
func others(r *console.Run) []console.Command {
	var others []console.Command
	for _, c := range r.Table.Cmds {
		if c.Ext == nil && !slices.Contains(everydayNames, c.Name) {
			others = append(others, c)
		}
	}
	slices.SortStableFunc(others, func(a, b console.Command) int { return allRank(a) - allRank(b) })
	return others
}

// everydayNames are the commands the program's help lists.
var everydayNames = []string{"status", "add", "remove", "enable", "disable", "restart", "events", "events ack",
	"sessions", "changes", "settings", "settings set"}

// allList is help all: the commands the program's help does not list, one
// line each.
func allList(r *console.Run) {
	o := r.Out
	o.Line(0, 0, "The commands outside the everyday list.")
	o.Blank()
	o.Line(0, 7, "Usage: nestbox <command> [options]")
	o.Blank()
	o.Heading("Commands:")
	var rows [][2]string
	for _, c := range others(r) {
		rows = append(rows, [2]string{console.ShortForm(c), c.Brief})
	}
	o.Entries(2, rows)
	list, known := extcmd.All(r)
	if !known {
		o.Blank()
		o.Verbatim(extensionsLater)
	}
	for _, row := range extensionRows(list) {
		o.Blank()
		o.Heading("Extension " + row[0] + ": " + row[1])
		if group := r.Table.Under([]string{row[0]}); len(group) > 0 {
			o.Entries(2, commandRows(group, ""))
		}
	}
	o.Blank()
	o.Line(0, 0, "Run 'nestbox help' for the everyday commands.")
	o.Line(0, 0, "Run 'nestbox help <command>' for more about a command.")
	o.Verbatim(onTheWeb)
}

// allOrder is the order of help all by a command's first word: the
// folders, the sessions history, the changes and settings, the versions, the login and usage, the
// diagnostics, the backup, the messages, the extensions, the setup.
var allOrder = []string{"folders", "expire", "sessions", "claude", "changes", "settings", "update", "login", "usage", "time", "logs", "diag",
	"backup", "inbox", "blocked", "extensions", "report", "api", "install", "uninstall", "autostart", "version"}

func allRank(c console.Command) int {
	if i := slices.Index(allOrder, c.Words[0]); i >= 0 {
		return i
	}
	return len(allOrder)
}

// nounHelp is the help of a word that heads several commands and is none
// itself (diag): what they are about and the commands.
func nounHelp(r *console.Run, name string, group []console.Command) {
	o := r.Out
	o.Line(0, 0, aboutLine(aboutNoun(r, name, group)))
	o.Blank()
	o.Line(0, 7, "Usage: nestbox "+name+" <command> [options]")
	o.Blank()
	o.Heading("Commands:")
	o.Entries(2, commandRows(group, ""))
	o.Blank()
	if len(group) > 0 && group[0].Ext != nil && group[0].Ext.Docs != "" {
		o.Verbatim("Documentation: " + r.Home(group[0].Ext.Docs))
		o.Blank()
	}
	o.Line(0, 0, "Run 'nestbox help <command>' for more about a command.")
}

// commandRows are the commands under a word, one line each. One that takes
// options of its own is marked, but for the command whose help this is.
func commandRows(group []console.Command, own string) [][2]string {
	var rows [][2]string
	for _, c := range group {
		form := console.ShortForm(c)
		if c.Name != own && len(c.Flags) > 0 {
			form += " [options]"
		}
		brief := c.Brief
		if c.ExtCommand.Disabled != "" {
			brief += " (turned off: it needs a newer nestbox)"
		}
		rows = append(rows, [2]string{form, brief})
	}
	return rows
}

// aboutLine is a sentence as the first line of a help: capitalised, with
// its full stop.
func aboutLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// usageLine is a command's synopsis without "nestbox" and without [--json],
// which every command takes and help names once.
func usageLine(c console.Command) string {
	return console.ShownForm(strings.Join(strings.Fields(strings.ReplaceAll(strings.TrimPrefix(c.Synopsis, "nestbox "), "[--json]", "")), " "))
}

func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}

// argDocs say what each positional argument of a synopsis is; a command's
// own meaning of one is keyed by the command's name and the argument.
var argDocs = map[string]string{
	"<name>":                   "a folder's short name",
	"<path>":                   "the folder's path",
	"<id>":                     "the id its list shows",
	"<key>":                    "a key of 'nestbox settings keys'",
	"<value>":                  "the new value",
	"<time>":                   "when the folder expires: a time in the host's zone, such as 2026-12-31 18:00, or a duration from now, such as 30d",
	"<action>":                 "what happens at expiry: disable or remove",
	"<address-or-id>":          "a session's address, such as web/3, or its id",
	"<argument>":               "an argument for Claude Code, passed on as it is",
	"<state>":                  "read or unread",
	"<key_path>":               "a Claude Code setting's key path, such as permissions.allow",
	"extensions add <source>":  "the extension's folder (./notes), its repository's address, or a name 'nestbox extensions available' lists",
	"extensions update <name>": "the extension's name, as 'nestbox extensions' shows it; every one when left out",
	"extensions set <name>":    "the extension's name, as 'nestbox extensions' shows it",
	"extensions start <name>":  "the extension's name, as 'nestbox extensions' shows it",
	"extensions stop <name>":   "the extension's name, as 'nestbox extensions' shows it",
	"extensions remove <name>": "the extension's name, as 'nestbox extensions' shows it",
	"extensions check <path>":  "the extension's folder",
	"report send <extension>":  "the extension's name, as 'nestbox extensions' shows it",
	"status <name>":            "one folder: the host line and that folder's row",
}

// commandHelp prints one command: what it does, its form, the commands it
// heads, its arguments, options and examples.
func commandHelp(r *console.Run, c console.Command) int {
	o := r.Out
	about := c.Brief
	if about == "" {
		about = firstSentence(c.Help)
	}
	o.Line(0, 0, aboutLine(about))
	if c.Ext != nil && c.Help != "" {
		o.Blank()
		for _, l := range strings.Split(c.Help, "\n") {
			o.Line(0, 0, l)
		}
	}
	o.Blank()
	o.Line(0, 7, "Usage: nestbox "+usageLine(c))
	if verbs := r.Table.Under(c.Words); len(verbs) > 1 {
		o.Blank()
		o.Heading("Commands:")
		o.Entries(2, commandRows(verbs, c.Name))
	}
	var args [][2]string
	for _, p := range console.Positionals(c.Command) {
		name := "<" + p.Name + ">"
		doc := argDocs[c.Name+" "+name]
		if doc == "" {
			doc = argDocs[name]
		}
		if c.Ext != nil {
			doc = c.ArgDocs[name]
		}
		args = append(args, [2]string{console.ShownForm(name), doc})
	}
	if len(args) > 0 {
		o.Blank()
		o.Heading("Arguments:")
		o.Entries(2, args)
	}
	var opts [][2]string
	for _, f := range c.Flags {
		name := "--" + f.Name
		if f.Short {
			name = "-" + f.Name
		}
		if f.Short && f.Name == "v" && takesVerbose(c.Command) {
			name += ", --verbose"
		}
		if f.Value != "" {
			name += " <" + f.Value + ">"
		}
		opts = append(opts, [2]string{name, f.Doc})
	}
	if c.List != nil {
		opts = append(opts, [2]string{"-q", "only the " + console.KeyHead(c.List) + ", one per line"})
		if c.List.Limit > 0 {
			opts = append(opts, [2]string{"--limit <n>", fmt.Sprintf("at most n rows (%d unless given); 0 for all", c.List.Limit)})
		}
	}
	if takesFields(c.Command) {
		opts = append(opts, [2]string{"--fields <a,b,c>", "only these fields; with --json"})
	}
	if takesVerbose(c.Command) && len(c.Command.Verbose) > 0 && shortFlag(c, "v") == nil {
		opts = append(opts, [2]string{"--verbose", "every field; with --json"})
	}
	if c.PassArgs {
		opts = append(opts, [2]string{"-h, --help", "usage and examples, as the first argument"})
	} else {
		opts = append(opts, sharedOptions...)
	}
	o.Blank()
	o.Heading("Options:")
	o.Entries(2, opts)
	if len(c.Examples) > 0 {
		o.Blank()
		o.Heading("Examples:")
		for _, e := range c.Examples {
			o.Verbatim("  " + e.Line)
		}
	}
	if len(r.Table.Under(c.Words)) > 1 {
		o.Blank()
		o.Line(0, 0, "Run 'nestbox help <command>' for more about a command.")
	}
	return api.ExitOK
}

// takesFields says whether a command takes --fields, which picks members of
// what a query or a read gives; a change or an action answers with one line.
func takesFields(c decl.Command) bool {
	return !c.NoFields && (c.Kind == decl.CommandQuery || c.Kind == decl.CommandRead)
}

// takesVerbose says whether a command takes --verbose: every query whose
// form is documented.
func takesVerbose(c decl.Command) bool { return c.JSON != nil && !c.JSONLines && takesFields(c) }

// extensionRows are the lines of the help's list of extensions.
func extensionRows(list []extform.Listed) [][2]string {
	var rows [][2]string
	for _, x := range list {
		brief := "problem; run 'nestbox extensions' to see it"
		if x.Reads() {
			brief = x.Description
		}
		rows = append(rows, [2]string{x.Name, brief})
	}
	return rows
}
