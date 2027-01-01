// Package docgen writes the reference documents from the declarations: the
// settings keys, event codes, MCP tools, terminal commands, the JSON of the queries,
// warden operations and marked limits that every module declares. A test of the whole program compares
// the files with the copies kept in the repository, so a changed declaration
// cannot leave the documents behind. The product page's reference pages are
// made from the documents (site/references.py), which holds them to one form.
package docgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"nestbox/internal/decl"
)

// notice is the first line of every generated file.
const notice = "<!-- This file is generated from the program's declarations; change the declaration, not this file. -->\n"

// Expected reads an expected output by the name an example gives it.
type Expected func(name string) (string, error)

// output is what an example's command line prints, from its expected output,
// or "" when it names none. A file that does not begin with the example's own
// command line, or that holds nothing after it, is an error, so no reference
// can show another command's output.
func (read Expected) output(e decl.Example) (string, error) {
	if e.Output == "" {
		return "", nil
	}
	text, err := read(e.Output)
	if err != nil {
		return "", fmt.Errorf("the output of %q: %w", e.Line, err)
	}
	shown, ok := strings.CutPrefix(text, "$ "+e.Line+"\n")
	if shown = strings.TrimRight(shown, "\n"); !ok || shown == "" {
		return "", fmt.Errorf("the expected output %s is not one of %q", e.Output, e.Line)
	}
	return shown, nil
}

// Files returns the generated documents by file name, in the order the
// declarations give their entries.
func Files(decls []*decl.Decl, read Expected) (map[string]string, error) {
	cmds, err := commands(decls, read)
	if err != nil {
		return nil, err
	}
	js, err := jsonForms(decls)
	if err != nil {
		return nil, err
	}
	tools, err := mcpTools(decls)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"settings.md":   settings(decls),
		"events.md":     eventCodes(decls),
		"mcp.md":        tools,
		"commands.md":   cmds,
		"operations.md": operations(decls),
		"limits.md":     limits(decls),
		"json.md":       js,
	}, nil
}

// cell makes text safe inside a table cell.
func cell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.Join(strings.Fields(s), " ")
}

// prose is a declared sentence as Markdown: a <name> outside backquotes is
// escaped, or a reader of the rendered page would not see it.
func prose(s string) string {
	parts := strings.Split(s, "`")
	for i := 0; i < len(parts); i += 2 {
		parts[i] = placeholder.ReplaceAllString(parts[i], `\<$1>`)
	}
	return strings.Join(parts, "`")
}

var placeholder = regexp.MustCompile(`<([a-z][a-z_-]*)>`)

func mono(s string) string {
	if s == "" {
		return ""
	}
	return "`" + cell(s) + "`"
}

func table(b *strings.Builder, header []string, rows [][]string) {
	b.WriteString("| " + strings.Join(header, " | ") + " |\n")
	b.WriteString("|" + strings.Repeat(" --- |", len(header)) + "\n")
	for _, r := range rows {
		b.WriteString("| " + strings.Join(r, " | ") + " |\n")
	}
	b.WriteString("\n")
}

// partsSentence says, where a document first uses the words, what the
// warden and the keeper are.
const partsSentence = "nestbox runs as two background processes: the keeper, which starts the folders' services and " +
	"keeps them running, and the warden, which answers commands and tools and does the rest of the work."

func head(title, intro string) *strings.Builder {
	var b strings.Builder
	b.WriteString(notice)
	fmt.Fprintf(&b, "\n# %s\n\n%s\n\n", title, intro)
	return &b
}

// confirmation is the Cf column: C for a change that needs confirmation, A for
// one applied at once; the suffix says when it takes effect (r at the next
// restart, s at the next start, i when the folder is idle).
func confirmation(k decl.Key) string {
	suffix := map[decl.Effect]string{decl.Now: "", decl.AtRestart: "r", decl.AtNextStart: "s", decl.WhenIdle: "i"}[k.Effect()]
	return k.Confirm().String() + suffix
}

func settings(decls []*decl.Decl) string {
	b := head("Settings", "Every settings key with its default, values, scope, confirmation and meaning, grouped by the first word of "+
		"its name. In the confirmation column C needs the user's confirmation and A is applied at once and recorded, but asked for in a session it is confirmed too; a suffix "+
		"says when it takes effect: r at the service's next restart, s at each service's next start, i when the folder is idle "+
		"or at once on request; no suffix, at once.")
	for _, g := range settingGroups(decls) {
		fmt.Fprintf(b, "## %s\n\n%s\n\n", g.name, settingAbout[g.name])
		var rows [][]string
		for _, k := range g.keys {
			meaning := prose(k.Doc())
			if k.Reserved() != "" {
				meaning += " Reserved: " + k.Reserved() + "."
			}
			rows = append(rows, []string{mono(k.Name()), mono(k.Default()), cell(k.Values()), k.Scope().String(), confirmation(k), cell(meaning)})
		}
		table(b, []string{"Key", "Default", "Values", "Scope", "Confirmation", "Meaning"}, rows)
		for _, k := range g.keys {
			if k.Details() == "" && len(k.Examples()) == 0 {
				continue
			}
			fmt.Fprintf(b, "### `%s`\n\n", k.Name())
			if k.Details() != "" {
				fmt.Fprintf(b, "%s\n\n", prose(k.Details()))
			}
			examples(b, k.Examples(), nil)
		}
	}
	fmt.Fprintf(b, "## Claude Code\n\n%s Claude Code's documentation has all of them: %s.\n\n", claudeAbout, claudeDocs)
	for _, s := range claudeSettings {
		fmt.Fprintf(b, "### `%s`\n\n%s\n\n```console\n$ %s\n```\n\n", s.key, s.doc, s.line())
	}
	return b.String()
}

// generalSettings is the group of the keys that share their first word with
// no other key.
const generalSettings = "general"

// settingAbout says what each group of keys is for.
var settingAbout = map[string]string{
	generalSettings: "Settings of the host that belong to no larger group.",
	"backup":        "Where backups of the sessions go, when they run and how long they are kept.",
	"blacklist":     "What nestbox must never write or pass on, whoever asks for it.",
	"blocked":       "How much is kept of the messages nestbox refused, and for how long. `nestbox blocked` lists them.",
	"defaults":      "The values a folder and the entry have when they set none of their own.",
	"events":        "Whether nestbox shows you its open events in your sessions, and how.",
	"entry":         "The entry's own values: the session from which you set up folders in the Claude app.",
	"folder":        "One folder's own values. Set them with `--folder <name>`.",
	"folders":       "How nestbox looks after the list of folders, and the daily record it keeps of them.",
	"inbox":         "How much the host's inbox holds, when status counts a message that is left lying, and whether nestbox shows you in your sessions what nobody has.",
	"limits":        "The caps on nestbox's own logs, and the free disk and memory below which you are told.",
	"messaging":     "How much one session may send to others.",
	"online":        "How soon a folder that is not online is restarted, and when you are told.",
	"provider":      "A key reserved for what Claude Code may come to do itself in place of nestbox.",
	"rules":         "Which folder gets a message sent without a target. They are in `rules.toml`.",
	"runs":          "Keys reserved for one-shot runs, which nestbox does not have.",
	"sessions":      "When a silent turn counts as ended, and the history kept of the sessions.",
	"summaries":     "Keys reserved for summaries of sessions, which nestbox does not make.",
	"update":        "How new versions of Claude Code and nestbox are checked for and taken.",
	"usage":         "The record of the account's usage.",
}

// keyGroup is the keys whose names share their first word, in the order they
// are declared.
type keyGroup struct {
	name string
	keys []decl.Key
}

// settingGroups lists the keys by the first word of their names, the general
// ones first and by name.
func settingGroups(decls []*decl.Decl) []keyGroup {
	byWord := map[string][]decl.Key{}
	for _, d := range decls {
		for _, k := range d.Keys() {
			word, _, _ := strings.Cut(k.Name(), ".")
			byWord[word] = append(byWord[word], k)
		}
	}
	general := keyGroup{name: generalSettings}
	var out []keyGroup
	for word, keys := range byWord {
		if len(keys) == 1 {
			general.keys = append(general.keys, keys[0])
			continue
		}
		out = append(out, keyGroup{word, keys})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	if len(general.keys) == 0 {
		return out
	}
	sort.Slice(general.keys, func(i, j int) bool { return general.keys[i].Name() < general.keys[j].Name() })
	return append([]keyGroup{general}, out...)
}

// examples writes command lines, each under its description and, where
// outputs has it, with what it prints.
func examples(b *strings.Builder, list []decl.Example, outputs []string) {
	if len(list) == 0 {
		return
	}
	b.WriteString("```console\n")
	for i, e := range list {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(b, "# %s\n$ %s\n", e.Doc, e.Line)
		if i < len(outputs) && outputs[i] != "" {
			fmt.Fprintf(b, "%s\n", outputs[i])
		}
	}
	b.WriteString("```\n\n")
}

// eventGroup is the event codes of one kind.
type eventGroup struct {
	name, about string
	codes       []eventCode
}

// eventCode is an event code with the module that declares it.
type eventCode struct {
	decl.Code
	module string
}

// status is the event in a few words as status shows it while it is open,
// with <name> in the place of a field's value; "" for a record.
func (c eventCode) status() string {
	if c.Kind() != decl.ActionEvent {
		return ""
	}
	return fieldPart.ReplaceAllString(c.Brief(), "<$1>")
}

// fieldPart is the place of an event's field in a brief text.
var fieldPart = regexp.MustCompile(`\{([a-z0-9_]+)\}`)

// eventGroups lists the event codes by kind, those that need the user first,
// each kind by name.
func eventGroups(decls []*decl.Decl) []eventGroup {
	groups := []eventGroup{
		{name: decl.ActionEvent.String(), about: "These need you. Each stays in `nestbox events` until its cause is gone or you acknowledge it with `nestbox events ack`."},
		{name: decl.RecordEvent.String(), about: "These only tell what happened and need nothing. `nestbox events --all` lists them."},
	}
	for _, d := range decls {
		for _, c := range d.Codes() {
			g := &groups[1]
			if c.Kind() == decl.ActionEvent {
				g = &groups[0]
			}
			owner := d.Module()
			if c.Shared() {
				owner = "shared (" + owner + ")"
			}
			g.codes = append(g.codes, eventCode{c, owner})
		}
	}
	for _, g := range groups {
		sort.Slice(g.codes, func(i, j int) bool { return g.codes[i].Name() < g.codes[j].Name() })
	}
	return groups
}

func eventCodes(decls []*decl.Decl) string {
	b := head("Events", "Every event code: what it means, the messages it can show, with what to do after the colon, and the few "+
		"words `nestbox status` has for it while it is open. `<name>` stands for a value of the event. In a session the tool "+
		"`events_list` lists the open events and `events_ack` acknowledges one. "+partsSentence)
	for _, g := range eventGroups(decls) {
		fmt.Fprintf(b, "## %s\n\n%s\n\n", g.name, g.about)
		for _, c := range g.codes {
			fmt.Fprintf(b, "### `%s`\n\n%s\n\n", c.Name(), prose(c.Doc()))
			for _, m := range c.Messages() {
				fmt.Fprintf(b, "- Message: `%s`\n", m)
			}
			if s := c.status(); s != "" {
				fmt.Fprintf(b, "- In status: `%s`\n", s)
			}
			fmt.Fprintf(b, "- Module: %s\n\n", c.module)
		}
	}
	return b.String()
}

// mcpIntro says what MCP is, how the tools are named and allowed in a session,
// and why a session may lack one.
const mcpIntro = "MCP (Model Context Protocol) is how Claude Code calls tools outside it. nestbox's plugin adds one MCP " +
	"server, `nestbox mcp`, to every session nestbox starts; these are its tools, grouped as the commands are. In a " +
	"session a tool is named `mcp__plugin_nestbox_nestbox__<tool>`. A tool whose Where is entry only is listed only " +
	"in the entry session, the one of the host's entry folder, and refused anywhere else. A deny rule in a folder's Claude Code settings turns " +
	"tools off there; `nestbox settings --effective` shows the rules in effect. An installed extension adds tools " +
	"named `ext_<extension>_<command>`, for its queries and actions only: `nestbox extensions` lists the extensions, " +
	"one rule allows their tools, and they are not listed here."

// mcpConfirmations says what each confirmation of a tool means; it follows
// the introduction, in the same block.
const mcpConfirmations = "Each tool has one of three confirmations:\n" +
	"- none: nestbox allows the tool in the sessions it starts, so a call does not ask.\n" +
	"- propose: allowed as none is, and what the tool proposes waits for your confirmation.\n" +
	"- asks: Claude Code asks before every call. An allow rule does not skip it, and dontAsk mode or a `-p` run denies " +
	"it (the limit `dontask_entry_confirms_by_terminal`)."

// toolKindsSentence leads the table of a tool's kinds.
const toolKindsSentence = "Each kind takes these fields in `content`; another field is refused."

// param is one parameter of a tool's input schema.
type param struct {
	name     string
	required bool
}

// params lists the parameters of an input schema in the order it declares
// them.
func params(schema json.RawMessage) ([]param, error) {
	if len(schema) == 0 {
		return nil, nil
	}
	var s struct {
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required"`
	}
	if err := json.Unmarshal(schema, &s); err != nil {
		return nil, err
	}
	if len(s.Properties) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(s.Properties))
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	var out []param
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, _ := t.(string)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
		out = append(out, param{name, slices.Contains(s.Required, name)})
	}
	return out, nil
}

// mcpTools is the document of the tools of nestbox's MCP server, grouped
// under the commands' groups, the groups by name. A tool whose group no
// command has is an error, so the two documents group alike.
func mcpTools(decls []*decl.Decl) (string, error) {
	b := head("MCP tools", mcpIntro+" "+partsSentence+" "+mcpConfirmations)
	groups := map[string]bool{}
	for _, g := range commandGroups(decls) {
		groups[g.name] = true
	}
	byGroup := map[string][]decl.Tool{}
	var names []string
	for _, d := range decls {
		for _, t := range d.Tools() {
			if !groups[t.Group] {
				return "", fmt.Errorf("tool %q: no command has the group %q", t.Name, t.Group)
			}
			if byGroup[t.Group] == nil {
				names = append(names, t.Group)
			}
			byGroup[t.Group] = append(byGroup[t.Group], t)
		}
	}
	sort.Strings(names)
	for _, g := range names {
		fmt.Fprintf(b, "## %s\n\n", g)
		for _, t := range byGroup[g] {
			ps, err := params(t.SchemaIn(decls))
			if err != nil {
				return "", fmt.Errorf("tool %q: %w", t.Name, err)
			}
			fmt.Fprintf(b, "### `%s`\n\n%s\n\n- Confirmation: %s\n", t.Name, prose(t.Description), t.Confirm.String())
			if t.EntryOnly {
				b.WriteString("- Where: entry only\n")
			}
			fmt.Fprintf(b, "- Operation: `%s`\n", t.Op)
			list := "none"
			if len(ps) > 0 {
				shown := make([]string, len(ps))
				for i, p := range ps {
					shown[i] = "`" + p.name + "`"
					if p.required {
						shown[i] += " (required)"
					}
				}
				list = strings.Join(shown, ", ")
			}
			fmt.Fprintf(b, "- Parameters: %s\n\n", list)
			if t.Proposes {
				fmt.Fprintf(b, "%s\n\n", toolKindsSentence)
				var rows [][]string
				for _, k := range decl.ProposedKinds(decls) {
					rows = append(rows, []string{mono(k.Name), cell(fieldsText(k))})
				}
				table(b, []string{"Kind", "Fields"}, rows)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n", nil
}

// kindsSentence says what the kinds of commands are and where they run.
const kindsSentence = "A command's kind says where it runs. A query runs anywhere: in a terminal, a script or a Claude Code " +
	"session. The others need a terminal of your own: a read shows kept content, an action acts at once, a change says what " +
	"it will do and asks where a confirmation is needed, a confirm answers a waiting change, and an install sets up or " +
	"removes nestbox itself. `nestbox inbox mark` runs anywhere too. With `actions.unattended` on, programs of the host may restart a folder, " +
	"update and back up without a terminal."

func commands(decls []*decl.Decl, read Expected) (string, error) {
	b := head("Terminal commands", "Every terminal command, grouped as the help groups them. Every command takes `--help`, and all but `nestbox claude` take `--json`. "+
		kindsSentence+" "+partsSentence)
	for _, g := range commandGroups(decls) {
		fmt.Fprintf(b, "## %s\n\n", g.name)
		if g.about != "" {
			fmt.Fprintf(b, "%s\n\n", prose(g.about))
		}
		for _, c := range g.commands {
			fmt.Fprintf(b, "### `%s`\n\n%s\n\n", c.Synopsis, prose(strings.TrimSpace(c.Help)))
			if c.Details != "" {
				fmt.Fprintf(b, "%s\n\n", prose(c.Details))
			}
			fmt.Fprintf(b, "Kind: %s.\n\n", c.Kind)
			if c.List != nil {
				fmt.Fprintf(b, "%s\n\n", listLine(c.List))
			}
			if len(c.Flags) > 0 {
				var rows [][]string
				for _, f := range c.Flags {
					rows = append(rows, []string{mono(optionForm(c, f)), cell(prose(f.Doc))})
				}
				table(b, []string{"Option", "Does"}, rows)
			}
			outputs := make([]string, len(c.Examples))
			for i, e := range c.Examples {
				var err error
				if outputs[i], err = read.output(e); err != nil {
					return "", err
				}
			}
			examples(b, c.Examples, outputs)
		}
	}
	return b.String(), nil
}

// group is the commands of one group, in the order they are declared.
type group struct {
	name, about string
	commands    []decl.Command
}

// commandGroups lists the commands by group, the groups by name.
func commandGroups(decls []*decl.Decl) []group {
	byName := map[string]*group{}
	var names []string
	for _, d := range decls {
		for _, c := range d.Commands() {
			n := c.Group
			if n == "" {
				n = "other"
			}
			if byName[n] == nil {
				byName[n] = &group{name: n}
				names = append(names, n)
			}
			byName[n].commands = append(byName[n].commands, c)
		}
	}
	sort.Strings(names)
	out := make([]group, len(names))
	for i, n := range names {
		out[i] = *byName[n]
		for _, d := range decls {
			for _, noun := range d.Nouns() {
				if noun.Name == n {
					out[i].about = noun.About
				}
			}
		}
	}
	return out
}

// optionForm is an option as it is typed: --name <value>, or -v, which a query
// whose JSON is documented takes as --verbose too.
func optionForm(c decl.Command, f decl.Flag) string {
	name := "--" + f.Name
	if f.Short {
		name = "-" + f.Name
	}
	if f.Short && f.Name == "v" && c.JSON != nil {
		name += ", --verbose"
	}
	if f.Value != "" {
		name += " <" + f.Value + ">"
	}
	return name
}

// listLine says what a command that prints a list takes of the shared options.
func listLine(l *decl.List) string {
	var cols, more []string
	for _, c := range l.Columns {
		if c.Full {
			more = append(more, c.Head)
		} else {
			cols = append(cols, c.Head)
		}
	}
	key := l.Columns[0]
	for _, c := range l.Columns {
		if l.Key != "" && c.Field == l.Key {
			key = c
		}
	}
	noun := strings.ToLower(key.Head) + "s"
	if strings.HasSuffix(key.Head, "S") {
		noun = strings.ToLower(key.Head) + "es" // addresses
	}
	full := ""
	if len(more) > 0 {
		full = ", and with `-v` " + strings.Join(more, ", ")
	}
	s := "A list with the columns " + strings.Join(cols, ", ") + full + "; `-q` prints only the " + noun + ", one per line."
	if l.Limit > 0 && len(l.CutWith) > 0 {
		opts := make([]string, len(l.CutWith))
		for i, o := range l.CutWith {
			opts[i] = "`--" + o + "`"
		}
		s += fmt.Sprintf(" With %s it keeps growing, so it shows %d rows unless `--limit <n>` or `--limit 0` says "+
			"otherwise; JSON carries `truncated` and `total`.", strings.Join(opts, " or "), l.Limit)
	} else if l.Limit > 0 {
		s += fmt.Sprintf(" It keeps growing, so it shows %d rows unless `--limit <n>` or `--limit 0` says otherwise; "+
			"JSON carries `truncated` and `total`.", l.Limit)
	}
	return s
}

func operations(decls []*decl.Decl) string {
	b := head("Warden operations", "Every operation the warden serves over its local socket. "+partsSentence)
	var rows [][]string
	for _, d := range decls {
		for _, o := range d.Ops() {
			rows = append(rows, []string{mono(o.Name), o.Kind.String(), d.Module(), cell(o.Doc)})
		}
	}
	table(b, []string{"Operation", "Kind", "Module", "Does"}, rows)
	if kinds := changeKinds(decls); len(kinds) > 0 {
		b.WriteString("\n## Kinds of change\n\nWhat nestbox changes for good is a change of one of these kinds, whoever asks for it: a command, " +
			"the settings menu, a session of the entry or a hand edit. Each but the hand edit has the operation of its name.\n\n")
		table(b, []string{"Kind", "Does", "Asked for by", "Confirmed", "Undone by a revert"}, kinds)
	}
	if kinds := versionKinds(decls); len(kinds) > 0 {
		b.WriteString("\n## Kinds of version\n\nWhat has versions on the host is one of these kinds. All of them stand in the same states, and one set of " +
			"words says how the updates of each stand.\n\n")
		table(b, []string{"Kind", "Versions", "Looked for by itself", "Tried first", "Goes back to"}, kinds)
	}
	return b.String()
}

// changeKinds are the rows of the kinds of change.
func changeKinds(decls []*decl.Decl) [][]string {
	var rows [][]string
	for _, k := range decl.ChangeKindsOf(decls) {
		if k.Reserved != "" {
			continue
		}
		var by []string
		for _, d := range decls {
			for _, c := range d.Commands() {
				if !c.Asks(k.Name) {
					continue
				}
				form := "nestbox " + c.Name
				if i := slices.IndexFunc(c.Flags, func(f decl.Flag) bool { return f.Op == k.Name }); i >= 0 {
					form += " --" + c.Flags[i].Name
				}
				by = append(by, mono(form))
			}
		}
		if k.Also != "" {
			by = append(by, k.Also)
		}
		if k.Session {
			by = append(by, "a session of the entry")
		}
		confirmed, undone := "always", k.Undone
		if k.Confirmed != "" {
			confirmed = k.Confirmed
		}
		if undone == "" {
			undone = "no; " + k.Instead
		}
		rows = append(rows, []string{mono(k.Name), cell(k.Doc), strings.Join(by, ", "), cell(confirmed), cell(undone)})
	}
	return rows
}

// fieldsText are a kind's fields in words, each with what it is, and the rule of
// which go together.
func versionKinds(decls []*decl.Decl) [][]string {
	var rows [][]string
	for _, d := range decls {
		for _, k := range d.VersionKinds() {
			by, trial := "no", "no"
			if k.Scheduled {
				by = "yes"
			}
			if k.Trial != "" {
				trial = "yes, the " + k.Trial
			}
			rows = append(rows, []string{mono(k.Name), cell(k.Doc), by, trial, cell(k.Back)})
		}
	}
	return rows
}

func fieldsText(k decl.ChangeKind) string {
	text := fieldsInWords(k.Fields(), ". ") + "."
	if k.Rule != "" {
		text += " Give " + k.Rule + "."
	}
	return text
}

func fieldsInWords(fields []decl.ChangeField, between string) string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = mono(f.Name)
		if f.Optional {
			out[i] += " (optional)"
		}
		out[i] += ": " + f.Doc
		if f.Is != "" {
			out[i] += " (" + f.Is + ")"
		}
		if len(f.Fields) > 0 {
			out[i] += ", with " + fieldsInWords(f.Fields, ", and ")
		}
	}
	return strings.Join(out, between)
}

func limits(decls []*decl.Decl) string {
	b := head("Limits", "Rules that cannot be met in some environments or with some Claude Code versions, and what holds instead. "+partsSentence)
	var rows [][]string
	for _, d := range decls {
		for _, l := range d.Limits() {
			where := strings.Join(l.Environments, ", ")
			if where == "" {
				where = "everywhere"
			}
			if l.AsRoot {
				// The program lists the limit only while it runs as root.
				if where == "everywhere" {
					where = "only while running as root"
				} else {
					where += ", only while running as root"
				}
			}
			if l.AtTimes {
				where += ", while the status lists it"
			}
			rows = append(rows, []string{mono(l.Name), where, cell(l.Text)})
		}
	}
	table(b, []string{"Limit", "Where", "Text"}, rows)
	return b.String()
}
