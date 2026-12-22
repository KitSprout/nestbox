package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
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
func (r *run) help(args []string) int {
	words := 0
	for words < len(args) && !strings.HasPrefix(args[words], "-") {
		words++
	}
	if words == 0 {
		r.everyday()
		return api.ExitOK
	}
	asked := args[:words]
	if _, _, own := r.t.find(asked); !own && len(r.t.under(asked)) == 0 {
		if x := r.installed(asked[0]); x != nil && x.Manifest == nil {
			return r.extensionProblem(x)
		}
	}
	if len(asked) == 1 && asked[0] == "all" {
		r.allList()
		return api.ExitOK
	}
	if c, rest, ok := r.t.find(asked); ok && len(rest) == 0 {
		return r.commandHelp(c)
	}
	if group := r.t.under(asked); len(group) > 0 {
		r.nounHelp(strings.Join(asked, " "), group)
		return api.ExitOK
	}
	return r.usage(nil, "no help for %q", strings.Join(asked, " "))
}

// aboutNoun is the sentence that says what a noun's commands are about: the
// help of the command that bears the noun's name, else of its first command.
func (r *run) aboutNoun(name string, group []command) string {
	if a := r.t.about[name]; a != "" {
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
	"  settings set <key> <value>  change a setting",
}

// everyday prints the help of the program.
func (r *run) everyday() {
	for _, l := range everydayHelp {
		if l == "" {
			r.out.Blank()
			continue
		}
		r.out.Verbatim(l)
	}
	o := r.out
	if list := r.extensions(); len(list) > 0 {
		o.Blank()
		o.Verbatim("Extensions:")
		for _, row := range extensionRows(list) {
			o.Verbatim(fmt.Sprintf("  %-26s  %s", row[0], row[1]))
		}
	}
	o.Blank()
	o.Heading("Others, listed by 'nestbox help all':")
	o.Line(2, 2, strings.Join(r.otherWords(), ", "))
	o.Blank()
	o.Line(0, 0, "Run 'nestbox help <command>' for more about a command.")
	o.Verbatim(onTheWeb)
}

// otherWords are the first words of the commands help all lists, in its
// order, without those the program's help shows already.
func (r *run) otherWords() []string {
	var words []string
	for _, c := range r.others() {
		w := c.words[0]
		if !slices.Contains(everydayNames, w) && !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	return words
}

// others are the commands outside the program's help, in the order of help all.
func (r *run) others() []command {
	var others []command
	for _, c := range r.t.cmds {
		if c.ext == nil && !slices.Contains(everydayNames, c.Name) {
			others = append(others, c)
		}
	}
	slices.SortStableFunc(others, func(a, b command) int { return allRank(a) - allRank(b) })
	return others
}

// everydayNames are the commands the program's help lists.
var everydayNames = []string{"status", "add", "remove", "enable", "disable", "restart", "events", "events ack",
	"sessions", "changes", "settings", "settings set"}

// allList is help all: the commands the program's help does not list, one
// line each.
func (r *run) allList() {
	o := r.out
	o.Line(0, 0, "The commands outside the everyday list.")
	o.Blank()
	o.Line(0, 7, "Usage: nestbox <command> [options]")
	o.Blank()
	o.Heading("Commands:")
	var rows [][2]string
	for _, c := range r.others() {
		rows = append(rows, [2]string{shortForm(c), c.Brief})
	}
	o.Entries(2, rows)
	for _, x := range r.extensions() {
		o.Blank()
		row := extensionRows([]*extension.Installed{x})[0]
		o.Heading("Extension " + row[0] + ": " + row[1])
		if x.Manifest != nil {
			o.Entries(2, commandRows(r.t.under([]string{x.Name}), ""))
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
	"backup", "inbox", "blocked", "extensions", "install", "uninstall", "autostart", "version"}

func allRank(c command) int {
	if i := slices.Index(allOrder, c.words[0]); i >= 0 {
		return i
	}
	return len(allOrder)
}

// nounHelp is the help of a word that heads several commands and is none
// itself (diag): what they are about and the commands.
func (r *run) nounHelp(name string, group []command) {
	o := r.out
	o.Line(0, 0, aboutLine(r.aboutNoun(name, group)))
	o.Blank()
	o.Line(0, 7, "Usage: nestbox "+name+" <command> [options]")
	o.Blank()
	o.Heading("Commands:")
	o.Entries(2, commandRows(group, ""))
	o.Blank()
	if len(group) > 0 && group[0].ext != nil && group[0].ext.Docs() != "" {
		o.Verbatim("Documentation: " + r.home(group[0].ext.Docs()))
		o.Blank()
	}
	o.Line(0, 0, "Run 'nestbox help <command>' for more about a command.")
}

// commandRows are the commands under a word, one line each. One that takes
// options of its own is marked, but for the command whose help this is.
func commandRows(group []command, own string) [][2]string {
	var rows [][2]string
	for _, c := range group {
		form := shortForm(c)
		if c.Name != own && len(c.Flags) > 0 {
			form += " [options]"
		}
		brief := c.Brief
		if c.extCommand.Disabled != "" {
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

// shortForm is a command's synopsis as help lists it: without "nestbox"
// and without its options, which its own help gives.
func shortForm(c command) string {
	var b strings.Builder
	depth, skip := 0, false
	syn := strings.TrimPrefix(c.Synopsis, "nestbox ")
	for i := 0; i < len(syn); i++ {
		ch := syn[i]
		if ch == '[' {
			if depth == 0 {
				rest := strings.TrimLeft(syn[i+1:], " ")
				skip = strings.HasPrefix(rest, "-")
			}
			depth++
		}
		if !skip {
			b.WriteByte(ch)
		}
		if ch == ']' {
			depth--
			if depth == 0 {
				skip = false
			}
		}
	}
	form := altOption.ReplaceAllString(strings.Join(strings.Fields(b.String()), " "), "")
	return shownForm(form)
}

// altOption is an alternative of a form that is an option ("| --folder
// <name>"), which help all leaves out with the other options.
var altOption = regexp.MustCompile(` \| --[a-z-]+( <[^>]+>)?`)

// argWord is an argument's name written with an underscore.
var argWord = regexp.MustCompile(`<[a-z]+(_[a-z]+)+>`)

// shownForm is a command's form as a person reads it: an argument's name
// in words (<key path>, not <key_path>).
func shownForm(s string) string {
	return argWord.ReplaceAllStringFunc(s, func(a string) string { return strings.ReplaceAll(a, "_", " ") })
}

// usageLine is a command's synopsis without "nestbox" and without [--json],
// which every command takes and help names once.
func usageLine(c command) string {
	return shownForm(strings.Join(strings.Fields(strings.ReplaceAll(strings.TrimPrefix(c.Synopsis, "nestbox "), "[--json]", "")), " "))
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
	"<address-or-id>":          "a session's address or id",
	"<argument>":               "an argument for Claude Code, passed on as it is",
	"<state>":                  "done, skipped or unread",
	"<key_path>":               "a Claude Code setting's key path, such as permissions.allow",
	"extensions add <source>":  "the extension's folder (./notes), its repository's address, or the name of one of nestbox's own",
	"extensions update <name>": "the extension's name, as 'nestbox extensions' shows it; every one when left out",
	"extensions set <name>":    "the extension's name, as 'nestbox extensions' shows it",
	"extensions remove <name>": "the extension's name, as 'nestbox extensions' shows it",
	"extensions check <path>":  "the extension's folder",
	"status <name>":            "one folder: the host line and that folder's row",
}

// commandHelp prints one command: what it does, its form, the commands it
// heads, its arguments, options and examples.
func (r *run) commandHelp(c command) int {
	o := r.out
	about := c.Brief
	if about == "" {
		about = firstSentence(c.Help)
	}
	o.Line(0, 0, aboutLine(about))
	if c.ext != nil && c.Help != "" {
		o.Blank()
		for _, l := range strings.Split(c.Help, "\n") {
			o.Line(0, 0, l)
		}
	}
	o.Blank()
	o.Line(0, 7, "Usage: nestbox "+usageLine(c))
	if verbs := r.t.under(c.words); len(verbs) > 1 {
		o.Blank()
		o.Heading("Commands:")
		o.Entries(2, commandRows(verbs, c.Name))
	}
	var args [][2]string
	for _, p := range positionals(c.Command) {
		name := "<" + p.name + ">"
		doc := argDocs[c.Name+" "+name]
		if doc == "" {
			doc = argDocs[name]
		}
		if c.ext != nil {
			doc = c.argDocs[name]
		}
		args = append(args, [2]string{shownForm(name), doc})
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
		if f.Value != "" {
			name += " <" + f.Value + ">"
		}
		opts = append(opts, [2]string{name, f.Doc})
	}
	if c.List != nil {
		opts = append(opts, [2]string{"-q", "only the " + keyHead(c.List) + ", one per line"})
		if c.List.Limit > 0 {
			opts = append(opts, [2]string{"--limit <n>", fmt.Sprintf("at most n rows (%d unless given); 0 for all", c.List.Limit)})
		}
	}
	if takesFields(c.Command) {
		opts = append(opts, [2]string{"--fields <a,b,c>", "only these fields; with --json"})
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
	if len(r.t.under(c.words)) > 1 {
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
