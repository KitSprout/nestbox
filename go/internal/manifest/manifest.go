// Package manifest reads and checks the manifest of an extension: a program of
// its own that adds commands to nestbox. It knows nothing of the extensions
// that are installed and runs none of them.
package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"nestbox/internal/releases"
)

// File is the manifest's name, at the extension's root.
const File = "nestbox-extension.json"

// Interface is the number of the contract between nestbox and an extension:
// the form of the manifest and of what the two exchange. Within one number the
// contract only grows.
const Interface = 2

const (
	// interfacesBack is how many numbers before the current one are served.
	//
	//nestbox:fixed extension_protocols_back
	interfacesBack = 2
	// lowestInterface is the first number there was.
	lowestInterface = 1
)

// served says whether nestbox serves extensions of the number n.
func served(n int) bool { return n >= max(Interface-interfacesBack, lowestInterface) && n <= Interface }

// Kinds of a command.
const (
	Query  = "query"  // reads; anyone may run it
	Action = "action" // does something; a session only where the user allowed it
	Change = "change" // changes the extension itself (log in); a person at a terminal
)

// Types of a setting, an argument or an option.
const (
	TypeText   = "text"
	TypeNumber = "number"
	TypePath   = "path"
	TypeSwitch = "switch" // on or off: a setting or an option
)

// Formats of a command's output.
const (
	FormatJSON = "json"
	FormatTab  = "tab"
)

// Types of an output column.
const (
	AsText    = "text"
	AsNumber  = "number"
	AsBytes   = "bytes"
	AsSeconds = "seconds"
	AsTime    = "time"
)

// servedText names the numbers served: "1 or 2".
func servedText() string {
	var out []string
	for n := lowestInterface; n <= Interface; n++ {
		if served(n) {
			out = append(out, strconv.Itoa(n))
		}
	}
	return strings.Join(out, " or ")
}

// Manifest is an extension's description of itself.
type Manifest struct {
	Interface int       `json:"interface"`
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	Brief     string    `json:"brief"`
	Docs      string    `json:"docs"` // its documentation: an address, or ./ and a file of it; "": none named
	Needs     Needs     `json:"needs"`
	Settings  []Setting `json:"settings"`
	Commands  []Command `json:"commands"`
	// Environment is what the commands are run with, each a way to prepare
	// it, in the author's order; none: they run as they are.
	Environment []Environment `json:"environment"`
	// Messages is what it does with messages; nil when it has none.
	Messages *Messages `json:"messages"`
	// Inbox makes it an inbox extension, which carries messages to people
	// elsewhere; nil for any other.
	Inbox *Inbox `json:"inbox,omitempty"`
	// Report is how it is given the report of the host; nil when it is not.
	Report *Reporting `json:"report"`
	// Service is its background service; nil when it has none.
	Service *Service `json:"service"`
	// Fetch, Health and Page are there since interface 2; nil when it has none.
	Fetch  *Fetch  `json:"fetch,omitempty"`
	Health *Health `json:"health,omitempty"`
	Page   *Page   `json:"page,omitempty"`
	// Skipped are the capabilities that it can do without and that this
	// nestbox passed over, by their fields.
	Skipped []string `json:"skipped,omitempty"`
	// NotRun are those that it cannot do without, and that this nestbox reads
	// and does not run yet: nothing of the extension is run then.
	NotRun []string `json:"not_run,omitempty"`
	// Notes are remarks for its author that hold up nothing.
	Notes []string `json:"notes,omitempty"`
}

// Environment is one way to prepare what an extension's commands need, such
// as their packages. Nestbox knows no tool: it runs Setup and puts Path first
// in PATH.
type Environment struct {
	Name  string   `json:"name"`
	Needs []string `json:"needs,omitempty"` // programs looked up in PATH
	// Setup prepares it, run in the extension's folder with no shell; none:
	// nothing to run.
	Setup []string `json:"setup,omitempty"`
	// Path are folders of the extension's, first in PATH when a command runs.
	Path []string `json:"path,omitempty"`
}

// Env finds an entry of the environment by its name.
func (m *Manifest) Env(name string) *Environment {
	for i := range m.Environment {
		if m.Environment[i].Name == name {
			return &m.Environment[i]
		}
	}
	return nil
}

// Dirs are the entry's Path made whole, in dir.
func (e *Environment) Dirs(dir string) []string {
	if e == nil {
		return nil
	}
	var out []string
	for _, p := range e.Path {
		out = append(out, filepath.Join(dir, p))
	}
	return out
}

// Needs is what an extension needs of the host.
type Needs struct {
	Nestbox   string   `json:"nestbox,omitempty"`   // the lowest version
	Programs  []string `json:"programs,omitempty"`  // names looked up in PATH
	Platforms []string `json:"platforms,omitempty"` // linux, macos; none: every one
}

// Setting is one value the user gives when the extension is added.
type Setting struct {
	Key      string   `json:"key" doc:"its name"`
	Ask      string   `json:"ask" doc:"the question it is asked with"`
	Type     string   `json:"type" doc:"text, number, path or switch"`
	Default  *string  `json:"default,omitempty" doc:"the value without an answer"`
	Optional bool     `json:"optional" doc:"whether it may stay without a value"`
	Choices  []string `json:"choices,omitempty" doc:"the values it takes; empty when it takes any"`
	Secret   bool     `json:"secret,omitempty" doc:"whether it is kept apart and never shown, as a password"`
}

// Arg is one positional argument of a command.
type Arg struct {
	Name     string   `json:"name" doc:"its name"`
	Brief    string   `json:"brief" doc:"what it is"`
	Type     string   `json:"type" doc:"text, number or path"`
	Choices  []string `json:"choices,omitempty" doc:"the values it takes; empty when it takes any"`
	Optional bool     `json:"optional" doc:"whether it may be left out"`
	Many     bool     `json:"many" doc:"whether it takes every word that is left"`
}

// Flag is one option of a command; it may always be left out.
type Flag struct {
	Name    string   `json:"name" doc:"its name, without the dashes"`
	Brief   string   `json:"brief" doc:"what it does"`
	Type    string   `json:"type" doc:"text, number, path or switch"`
	Choices []string `json:"choices,omitempty" doc:"the values it takes; empty when it takes any"`
}

// Column is one column of a command's output.
type Column struct {
	Field string `json:"field" doc:"the member of a row"`
	Head  string `json:"head" doc:"its heading in a table"`
	As    string `json:"as" doc:"text, number, bytes, seconds or time"`
}

// Output is the form of what a command prints, when it prints rows.
type Output struct {
	Format  string   `json:"format" doc:"how the program writes its rows: json or tab"`
	Rows    string   `json:"-"` // the member of a JSON object that holds the rows; "" for an array
	Columns []Column `json:"columns" doc:"the columns"`
}

// Command is one command an extension adds.
type Command struct {
	Name     string        `json:"name"`
	Kind     string        `json:"kind"`
	Brief    string        `json:"brief"`
	Help     string        `json:"help"`
	Args     []Arg         `json:"args"`
	Flags    []Flag        `json:"flags"`
	Examples []string      `json:"examples"`
	Output   *Output       `json:"output"`
	Run      []string      `json:"run"`
	Timeout  time.Duration `json:"timeout"` // 0: none given
	// Disabled says why this nestbox does not run the command: it uses
	// something this version does not know. "" for a command that runs.
	Disabled string `json:"disabled"`
}

// Command finds a command by its name.
func (m *Manifest) Command(name string) (Command, bool) {
	for _, c := range m.Commands {
		if c.Name == name {
			return c, true
		}
	}
	return Command{}, false
}

// Actions are the commands that Claude may be let run.
func (m *Manifest) Actions() []Command {
	var out []Command
	for _, c := range m.Commands {
		if c.Kind == Action && c.Disabled == "" {
			out = append(out, c)
		}
	}
	return out
}

// Setting finds a setting by its key.
func (m *Manifest) Setting(key string) (Setting, bool) {
	for _, s := range m.Settings {
		if s.Key == key {
			return s, true
		}
	}
	return Setting{}, false
}

// ManifestError is every reason a manifest cannot be used.
type ManifestError struct {
	Problems []string
	// Rests says that the manifest is of another number than interface 1, or asks for
	// a newer nestbox or for something that only one may know, so that nothing of the
	// extension may be run, also not what was kept of it from before.
	Rests bool
	// Whole is the manifest where nothing is wrong with it but that it asks for something
	// that this nestbox does not run yet; nil otherwise.
	Whole *Manifest
	// Version and Brief are what it says of the two all the same, "" for one that does not
	// read.
	Version, Brief string
}

func (e *ManifestError) Error() string { return strings.Join(e.Problems, "; ") }

var (
	nameForm   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	fieldForm  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
	numberForm = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
	// jsonNumber is a number as JSON writes it, which a number's choice is
	// in a tool's schema: no leading zero.
	jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)
	// newer is a placeholder of run this nestbox does not fill yet.
	newer = regexp.MustCompile(`\{(bin|settings\.[^}]*)\}`)
)

const (
	nameMin, nameMax = 2, 12 // an extension's name
	commandMax       = 18    // a command's words, so a tool's name stays within 64 characters
	wordMax          = 30    // a setting's key, an argument, an option
)

// reservedFlags are the options every command or list takes from nestbox.
var reservedFlags = []string{"json", "fields", "limit", "plain", "help", "h", "q"}

// sharedFlags are options with one meaning in every command, and the type
// they are declared with.
var sharedFlags = map[string]string{"since": TypeText, "until": TypeText, "all": TypeSwitch, "folder": TypeText}

// CheckName says why name cannot be an extension's name by its form; nil when
// it can. Whether it is free is not looked at.
func CheckName(name string) error {
	if len(name) < nameMin || len(name) > nameMax || !nameForm.MatchString(name) {
		return fmt.Errorf("%q is not a name for an extension: it takes %d to %d lower-case letters, digits and hyphens, "+
			"a letter first", name, nameMin, nameMax)
	}
	return nil
}

// Parse reads a manifest. version is the running nestbox's, which a lowest
// version is compared with ("" or a version that is no release: not
// compared). The error is a *ManifestError with every problem found. A command
// that uses something this nestbox does not know is kept, disabled.
func Parse(b []byte, version string) (*Manifest, error) {
	p := &parser{}
	m := p.manifest(b, version)
	if len(p.problems) > 0 {
		e := &ManifestError{Problems: p.problems, Rests: p.number != 0 && p.number != 1 || p.newer > 0 || p.tooOld}
		e.Version, e.Brief = Said(b)
		return nil, e
	}
	return m, nil
}

type parser struct {
	problems []string
	// newer counts those that are something a newer nestbox may know.
	newer int
	// number is the manifest's interface, 0 while it was not read. From 2 on
	// null is no value anywhere; interface 1 takes it for a command's help.
	number int
	// can are the capabilities the extension can do without.
	can []string
	// tooOld says that this nestbox does not run the manifest as a whole.
	tooOld bool
}

func (p *parser) bad(format string, a ...any) {
	p.problems = append(p.problems, fmt.Sprintf(format, a...))
}

// unknown is bad for something a newer nestbox may know, what in words.
func (p *parser) unknown(what string, a ...any) {
	p.newer++
	p.bad("%s", notKnown(fmt.Sprintf(what, a...)))
}

// unknownAt is unknown for something in the part where.
func (p *parser) unknownAt(where, what string, a ...any) {
	p.newer++
	p.bad("%s: %s", where, notKnown(fmt.Sprintf(what, a...)))
}

// object reads a JSON object and returns its members and the names of those
// that are not in known; a name that starts with x- is the author's own.
func (p *parser) object(raw json.RawMessage, where string, known ...string) (map[string]json.RawMessage, []string) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		p.bad("%s must be an object", where)
		return nil, nil
	}
	var unknown []string
	for k := range m {
		if !slices.Contains(known, k) && !strings.HasPrefix(k, "x-") {
			unknown = append(unknown, k)
		}
	}
	slices.Sort(unknown)
	return m, unknown
}

// text reads a text of one line; "" when it is not there or is not one.
func (p *parser) text(raw json.RawMessage, where string) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil || isNull(raw) {
		p.bad("%s must be text", where)
		return ""
	}
	if strings.ContainsFunc(s, unicode.IsControl) {
		p.bad("%s must be one line", where)
		return ""
	}
	return s
}

func (p *parser) flag(raw json.RawMessage, where string) bool {
	var b bool
	if len(raw) > 0 && (json.Unmarshal(raw, &b) != nil || string(raw) == "null") {
		p.bad("%s must be true or false", where)
	}
	return b
}

func (p *parser) list(raw json.RawMessage, where string) []json.RawMessage {
	var l []json.RawMessage
	if len(raw) > 0 && (json.Unmarshal(raw, &l) != nil || isNull(raw)) {
		p.bad("%s must be a list", where)
	}
	return l
}

func (p *parser) texts(raw json.RawMessage, where string) []string {
	var out []string
	for _, r := range p.list(raw, where) {
		if s := p.text(r, "each of "+where); s != "" {
			out = append(out, s)
		} else if string(bytes.TrimSpace(r)) == `""` {
			p.bad("each of %s must not be empty", where)
		}
	}
	return out
}

// scalar is a text or a number as text.
func scalar(raw json.RawMessage) (string, bool) {
	if isNull(raw) {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String(), true
	}
	return "", false
}

// isNull says whether raw is JSON's null, which no value is.
func isNull(raw json.RawMessage) bool { return string(bytes.TrimSpace(raw)) == "null" }

// name reads the name of a setting, an argument or an option.
func (p *parser) name(raw json.RawMessage, where string) string {
	s := p.text(raw, "the name of "+where)
	if s == "" || len(s) > wordMax || !nameForm.MatchString(s) {
		p.bad("%s needs a name of at most %d lower-case letters, digits and hyphens, a letter first", where, wordMax)
	}
	return s
}

// notKnown is the reason for something a newer nestbox may know.
func notKnown(what string) string {
	return what + " is not known to this version of nestbox; a newer one may know it"
}

func (p *parser) manifest(b []byte, version string) *Manifest {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	var any json.RawMessage
	if err := json.Unmarshal(b, &any); err != nil {
		line := 1
		if se, ok := err.(*json.SyntaxError); ok {
			line += bytes.Count(b[:min(int(se.Offset), len(b))], []byte("\n"))
		}
		p.bad("%s is not valid JSON: line %d: %v", File, line, err)
		return nil
	}
	top, unknown := p.object(b, File, "interface", "name", "version", "brief", "docs", "needs", "settings", "commands", "environment", "messages", "inbox", "report", "service")
	if top == nil {
		return nil
	}
	m := &Manifest{Settings: []Setting{}, Commands: []Command{}}
	if raw, ok := top["interface"]; !ok || isNull(raw) || json.Unmarshal(raw, &m.Interface) != nil {
		p.bad("interface must be the number of the contract the manifest is written for: %s", servedText())
		return nil
	}
	p.number = m.Interface
	if !served(m.Interface) {
		p.tooOld = true
		p.bad("interface %d is not served by this version", m.Interface)
		if needs := (&parser{}).needs(top["needs"]); !enough(version, needs.Nestbox) {
			p.bad("needs nestbox %s or newer; this is %s", needs.Nestbox, version)
		}
		return nil
	}
	if m.Interface > 1 {
		_, unknown = p.object(b, File, part("").Names()...)
	}
	if m.Needs = p.needs(top["needs"]); len(p.problems) == 0 && !enough(version, m.Needs.Nestbox) {
		// The other fields may be ones this version does not know: the newer
		// nestbox comes first.
		p.tooOld = true
		p.bad("needs nestbox %s or newer; this is %s", m.Needs.Nestbox, version)
		return nil
	}
	if m.Interface > 1 {
		unknown = p.optional(m, top, unknown)
	}
	for _, k := range unknown {
		p.unknown("the field %q", k)
	}
	m.Name = p.text(top["name"], "name")
	if err := CheckName(m.Name); err != nil {
		p.bad("name: %v", err)
	}
	if m.Version = p.text(top["version"], "version"); !releases.ValidVersion(m.Version) {
		p.bad("version must be three numbers, such as 1.0.0")
	}
	if m.Brief = p.text(top["brief"], "brief"); m.Brief == "" {
		p.bad("brief is missing: one line that says what the extension is for")
	}
	if raw, ok := top["docs"]; ok {
		m.Docs = p.docs(raw)
	}
	for i, raw := range p.list(top["settings"], "settings") {
		s := p.setting(raw, i)
		if _, twice := m.Setting(s.Key); twice && s.Key != "" {
			p.bad("setting %q is there twice", s.Key)
		}
		m.Settings = append(m.Settings, s)
	}
	for i, raw := range p.list(top["commands"], "commands") {
		c := p.command(raw, i)
		if _, twice := m.Command(c.Name); twice && c.Name != "" {
			p.bad("command %q is there twice", c.Name)
		}
		m.Commands = append(m.Commands, c)
	}
	if raw, ok := top["environment"]; ok {
		m.Environment = p.environment(raw)
	}
	if m.Interface > 1 {
		p.interface2(m, top)
		return m
	}
	if raw, ok := top["messages"]; ok {
		m.Messages = p.messages(raw)
	}
	if raw, ok := top["inbox"]; ok {
		m.Inbox = p.inbox(raw, m)
	}
	if m.Messages != nil && m.Inbox == nil && Takes(m.Messages.Subscribe, TakesState) {
		p.bad("messages.subscribe takes the kind state, which only an inbox extension takes: one with inbox")
	}
	if raw, ok := top["report"]; ok {
		m.Report = p.report(raw)
	}
	if raw, ok := top["service"]; ok {
		m.Service = p.service(raw)
	}
	if len(m.Commands) == 0 && m.Messages == nil && m.Report == nil && m.Service == nil && len(p.problems) == 0 {
		p.bad("there is no command, no messages, no report and no service")
	}
	return m
}

// enough says whether version is at least lowest; a build that is no
// release is taken as new enough.
func enough(version, lowest string) bool {
	return lowest == "" || !releases.ValidVersion(version) || releases.Compare(version, lowest) >= 0
}

// docs reads where the extension's documentation is.
func (p *parser) docs(raw json.RawMessage) string {
	n := len(p.problems)
	s := p.text(raw, "docs")
	if len(p.problems) > n {
		return ""
	}
	if f, ok := strings.CutPrefix(s, "./"); ok && filepath.IsLocal(f) && filepath.Clean(f) != "." {
		return s
	}
	if u, err := url.Parse(s); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && !strings.Contains(s, " ") {
		return s
	}
	if u, err := url.Parse(s); err == nil && u.User != nil {
		p.bad("docs: an address with a name or a password in it is not taken")
		return ""
	}
	p.bad("docs: %q is neither an address, https://..., nor a file of the extension, ./...", s)
	return ""
}

func (p *parser) needs(raw json.RawMessage) Needs {
	var n Needs
	if len(raw) == 0 {
		return n
	}
	m, unknown := p.object(raw, "needs", "nestbox", "programs", "platforms")
	for _, k := range unknown {
		p.unknown("needs.%s", k)
	}
	if n.Nestbox = p.text(m["nestbox"], "needs.nestbox"); n.Nestbox != "" && !releases.ValidVersion(n.Nestbox) {
		p.bad("needs.nestbox must be a version, such as 0.3.0")
		n.Nestbox = ""
	}
	n.Programs = p.texts(m["programs"], "needs.programs")
	for _, s := range n.Programs {
		if strings.ContainsAny(s, "/ ") {
			p.bad("needs.programs: %q is not a program's name", s)
		}
	}
	n.Platforms = p.texts(m["platforms"], "needs.platforms")
	for _, s := range n.Platforms {
		if s != "linux" && s != "macos" {
			p.bad("needs.platforms: %q is not linux or macos", s)
		}
	}
	return n
}

// environment reads the ways to prepare an extension's environment.
func (p *parser) environment(raw json.RawMessage) []Environment {
	var out []Environment
	n := len(p.problems)
	list := p.list(raw, "environment")
	if len(list) == 0 && len(p.problems) == n {
		p.bad("environment must hold at least one entry")
	}
	for i, r := range list {
		where := fmt.Sprintf("environment entry %d", i+1)
		m, unknown := p.object(r, where, "name", "needs", "setup", "path")
		if m == nil {
			continue
		}
		e := Environment{Name: p.name(m["name"], where)}
		if e.Name != "" {
			where = fmt.Sprintf("environment entry %q", e.Name)
		}
		for _, k := range unknown {
			p.unknownAt(where, "the field %q", k)
		}
		if slices.ContainsFunc(out, func(o Environment) bool { return o.Name == e.Name }) && e.Name != "" {
			p.bad("environment entry %q is there twice", e.Name)
		}
		e.Needs = p.texts(m["needs"], "needs of "+where)
		for _, s := range e.Needs {
			if strings.ContainsAny(s, "/ ") {
				p.bad("needs of %s: %q is not a program's name", where, s)
			}
		}
		if raw, ok := m["setup"]; ok {
			if e.Setup = p.texts(raw, "setup of "+where); len(e.Setup) == 0 {
				p.bad("setup of %s must name a program", where)
			}
			if slices.ContainsFunc(e.Setup, func(w string) bool { return strings.ContainsRune(w, 0) }) {
				p.bad("setup of %s holds a zero byte", where)
			}
		}
		e.Path = p.texts(m["path"], "path of "+where)
		for _, d := range e.Path {
			if c := filepath.Clean(d); filepath.IsAbs(d) || c == ".." || strings.HasPrefix(c, "../") || strings.HasPrefix(d, "~") {
				p.bad("path of %s: %q is not a folder inside the extension's", where, d)
			}
		}
		out = append(out, e)
	}
	return out
}

// choices reads the values a setting, an argument or an option takes.
func (p *parser) choices(raw json.RawMessage, typ, where string) []string {
	var out []string
	for _, r := range p.list(raw, "the choices of "+where) {
		s, ok := scalar(r)
		if !ok || s == "" || checkValue(typ, nil, s) != nil || typ == TypeNumber && !jsonNumber.MatchString(s) {
			p.bad("a choice of %s is no %s", where, typ)
			continue
		}
		out = append(out, s)
	}
	if len(out) > 0 && (typ == TypePath || typ == TypeSwitch) {
		p.bad("%s is a %s and takes no choices", where, typ)
	}
	return out
}

func (p *parser) setting(raw json.RawMessage, i int) Setting {
	where := fmt.Sprintf("setting %d", i+1)
	m, unknown := p.object(raw, where, "key", "ask", "type", "default", "optional", "choices", "secret")
	if m == nil {
		return Setting{}
	}
	s := Setting{Key: p.name(m["key"], where)}
	if s.Key != "" {
		where = fmt.Sprintf("setting %q", s.Key)
	}
	for _, k := range unknown {
		p.unknownAt(where, "the field %q", k)
	}
	if s.Ask = p.text(m["ask"], "ask of "+where); s.Ask == "" {
		p.bad("%s has no ask, the question it is asked with", where)
	}
	if s.Type = p.text(m["type"], "type of "+where); s.Type == "" {
		s.Type = TypeText
	}
	if !slices.Contains([]string{TypeText, TypeNumber, TypePath, TypeSwitch}, s.Type) {
		p.unknownAt(where, "the type %q", s.Type)
		return s
	}
	s.Optional = p.flag(m["optional"], "optional of "+where)
	s.Choices = p.choices(m["choices"], s.Type, where)
	if s.Secret = p.flag(m["secret"], "secret of "+where); s.Secret {
		_, hasDefault := m["default"]
		if s.Type != TypeText || hasDefault || len(s.Choices) > 0 {
			p.bad("%s is a secret: a text without a default or choices", where)
			return s
		}
	}
	if d, ok := m["default"]; ok {
		var on bool
		v, isScalar := scalar(d)
		switch {
		case s.Type == TypeSwitch && !isNull(d) && json.Unmarshal(d, &on) == nil:
			v = map[bool]string{true: On, false: Off}[on]
		case s.Type == TypeSwitch:
			p.bad("the default of %s must be true or false", where)
			return s
		case !isScalar || v == "":
			p.bad("the default of %s must be a text or a number", where)
			return s
		}
		if err := checkValue(s.Type, s.Choices, v); err != nil {
			p.bad("the default of %s: %v", where, err)
		}
		s.Default = &v
	}
	return s
}

// On and Off are the values of a switch.
const (
	On  = "1"
	Off = "0"
)

// checkValue says why text is no value of the type and choices; nil when it
// is one.
func checkValue(typ string, choices []string, text string) error {
	switch {
	case strings.ContainsRune(text, 0):
		return fmt.Errorf("a value cannot hold a zero byte")
	case len(choices) > 0 && !slices.Contains(choices, text):
		return fmt.Errorf("%q is none of %s", text, strings.Join(choices, ", "))
	case typ == TypeNumber && !numberForm.MatchString(text):
		return fmt.Errorf("%q is not a number", text)
	case typ == TypeSwitch && text != On && text != Off:
		return fmt.Errorf("%q is not yes or no", text)
	case typ == TypePath && text == "":
		return fmt.Errorf("a path cannot be empty")
	}
	return nil
}

// command reads one command. What this nestbox does not know in it disables
// the command, and nothing more of it is checked.
func (p *parser) command(raw json.RawMessage, i int) Command {
	where := fmt.Sprintf("command %d", i+1)
	m, unknown := p.object(raw, where, "name", "kind", "brief", "help", "args", "flags", "examples", "output", "run", "timeout")
	if m == nil {
		return Command{}
	}
	c := Command{Args: []Arg{}, Flags: []Flag{}, Examples: []string{}}
	disable := func(what string) Command {
		c.Disabled = notKnown(what)
		return c
	}
	if _, ok := m["name"]; !ok {
		return disable("a command without a name")
	}
	c.Name = p.text(m["name"], "name of "+where)
	if words := strings.Split(c.Name, " "); len(c.Name) > commandMax || len(words) > 2 ||
		slices.ContainsFunc(words, func(w string) bool { return !nameForm.MatchString(w) }) {
		p.bad("%s: %q is not a command's name: it takes one or two words of lower-case letters, digits and hyphens, "+
			"at most %d characters together", where, c.Name, commandMax)
		return c
	}
	if c.Name == "help" || strings.HasPrefix(c.Name, "help ") {
		p.bad("%s: help is nestbox's own word", where)
	}
	where = fmt.Sprintf("command %q", c.Name)
	// The brief is read first, so a disabled command has its line in the help.
	c.Brief = p.text(m["brief"], "brief of "+where)
	if len(unknown) > 0 {
		return disable(fmt.Sprintf("the field %q", unknown[0]))
	}
	if c.Brief == "" {
		p.bad("%s has no brief, the line that says what it does", where)
	}
	switch c.Kind = p.text(m["kind"], "kind of "+where); c.Kind {
	case Query, Action, Change:
	case "":
		p.bad("%s has no kind: query, action or change", where)
	default:
		return disable(fmt.Sprintf("the kind %q", c.Kind))
	}
	var help string
	if raw, ok := m["help"]; ok && (json.Unmarshal(raw, &help) != nil || p.number > 1 && isNull(raw)) {
		p.bad("help of %s must be text", where)
	}
	c.Help = strings.TrimSpace(help)
	if t := p.text(m["timeout"], "timeout of "+where); t != "" {
		d, err := time.ParseDuration(t)
		if err != nil || d <= 0 {
			p.bad("the timeout of %s must be a duration, such as 30s or 5m", where)
		}
		if c.Kind != Query {
			p.bad("%s has a timeout, which only a query takes", where)
		}
		c.Timeout = d
	}
	if why := p.arguments(&c, m, where); why != "" {
		return disable(why)
	}
	if why := p.run(&c, m["run"], where); why != "" {
		return disable(why)
	}
	if raw, ok := m["output"]; ok {
		out, why := p.output(raw, where)
		if why != "" {
			return disable(why)
		}
		c.Output = out
	}
	c.Examples = append(c.Examples, p.texts(m["examples"], "the examples of "+where)...)
	for _, e := range c.Examples {
		if !strings.HasPrefix(e+" ", c.Name+" ") {
			p.bad("%s: the example %q does not start with the command's name; nestbox writes 'nestbox' and the "+
				"extension's name before it", where, e)
		}
	}
	return c
}

// arguments reads the arguments and options of a command; it returns what
// this nestbox does not know in them.
func (p *parser) arguments(c *Command, m map[string]json.RawMessage, where string) (unknownPart string) {
	seen := map[string]bool{}
	once := func(name string) {
		if name != "" && seen[name] {
			p.bad("%s has %q twice among its arguments and options", where, name)
		}
		seen[name] = true
	}
	args := p.list(m["args"], "args of "+where)
	for i, raw := range args {
		at := fmt.Sprintf("argument %d of %s", i+1, where)
		f, unknown := p.object(raw, at, "name", "brief", "type", "choices", "optional", "many")
		if f == nil {
			continue
		}
		if len(unknown) > 0 {
			return fmt.Sprintf("the field %q of an argument", unknown[0])
		}
		a := Arg{Name: p.name(f["name"], at), Type: p.text(f["type"], "type of "+at),
			Optional: p.flag(f["optional"], "optional of "+at), Many: p.flag(f["many"], "many of "+at)}
		if a.Brief = p.text(f["brief"], "brief of "+at); a.Brief == "" {
			p.bad("%s has no brief, the line that says what it is", at)
		}
		if a.Type == "" {
			a.Type = TypeText
		}
		if !slices.Contains([]string{TypeText, TypeNumber, TypePath}, a.Type) {
			return fmt.Sprintf("the type %q of an argument", a.Type)
		}
		a.Choices = p.choices(f["choices"], a.Type, at)
		once(a.Name)
		if n := len(c.Args); n > 0 && c.Args[n-1].Optional && !a.Optional {
			p.bad("%s: an argument that may be left out comes after those that may not", where)
		}
		if a.Many && i < len(args)-1 {
			p.bad("%s: only the last argument can take many values", where)
		}
		c.Args = append(c.Args, a)
	}
	for i, raw := range p.list(m["flags"], "flags of "+where) {
		at := fmt.Sprintf("option %d of %s", i+1, where)
		f, unknown := p.object(raw, at, "name", "brief", "type", "choices")
		if f == nil {
			continue
		}
		if len(unknown) > 0 {
			return fmt.Sprintf("the field %q of an option", unknown[0])
		}
		g := Flag{Name: p.name(f["name"], at), Type: p.text(f["type"], "type of "+at)}
		if g.Brief = p.text(f["brief"], "brief of "+at); g.Brief == "" {
			p.bad("%s has no brief, the line that says what it does", at)
		}
		if g.Type == "" {
			g.Type = TypeText
		}
		if !slices.Contains([]string{TypeText, TypeNumber, TypePath, TypeSwitch}, g.Type) {
			return fmt.Sprintf("the type %q of an option", g.Type)
		}
		g.Choices = p.choices(f["choices"], g.Type, at)
		once(g.Name)
		if slices.Contains(reservedFlags, g.Name) {
			p.bad("%s: --%s is nestbox's own option", where, g.Name)
		}
		if typ, ok := sharedFlags[g.Name]; ok && (g.Type != typ || len(g.Choices) > 0) {
			p.bad("%s: --%s means the same in every command of nestbox and has the type %s", where, g.Name, typ)
		}
		c.Flags = append(c.Flags, g)
	}
	return ""
}

func (p *parser) run(c *Command, raw json.RawMessage, where string) (unknownPart string) {
	var words []string
	if len(raw) == 0 || json.Unmarshal(raw, &words) != nil || len(words) == 0 || words[0] == "" {
		p.bad("%s has no run, the list of the program and its first arguments", where)
		return ""
	}
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) == nil && slices.ContainsFunc(parts, isNull) { // null decodes as ""
		p.bad("each of run of %s must be text", where)
		return ""
	}
	for _, w := range words {
		if x := newer.FindString(w); x != "" {
			return fmt.Sprintf("%s in run", x)
		}
		if strings.ContainsRune(w, 0) {
			p.bad("run of %s holds a zero byte", where)
		}
	}
	if f := words[0]; strings.Contains(f, "/") && !strings.HasPrefix(f, "./") && !strings.HasPrefix(f, "/") {
		p.bad("%s runs %q: a file of the extension is written ./%s", where, f, f)
	}
	c.Run = words
	return ""
}

func (p *parser) output(raw json.RawMessage, where string) (*Output, string) {
	m, unknown := p.object(raw, "output of "+where, "format", "rows", "columns")
	if m == nil {
		return nil, ""
	}
	if len(unknown) > 0 {
		return nil, fmt.Sprintf("the field %q of output", unknown[0])
	}
	o := &Output{Format: p.text(m["format"], "format of "+where), Rows: p.text(m["rows"], "rows of "+where)}
	switch o.Format {
	case "":
		o.Format = FormatJSON
	case FormatJSON, FormatTab:
	default:
		return nil, fmt.Sprintf("the format %q", o.Format)
	}
	if o.Rows != "" && o.Format == FormatTab {
		p.bad("%s: rows names a member of JSON output and does not go with the format tab", where)
	}
	for i, r := range p.list(m["columns"], "columns of "+where) {
		at := fmt.Sprintf("column %d of %s", i+1, where)
		var col Column
		if json.Unmarshal(r, &col.Field) != nil {
			f, unknown := p.object(r, at, "field", "head", "as")
			if f == nil {
				continue
			}
			if len(unknown) > 0 {
				return nil, fmt.Sprintf("the field %q of a column", unknown[0])
			}
			col = Column{Field: p.text(f["field"], "field of "+at), Head: p.text(f["head"], "head of "+at), As: p.text(f["as"], "as of "+at)}
		}
		if !fieldForm.MatchString(col.Field) {
			p.bad("%s needs a field: letters, digits, _ and -", at)
		}
		if slices.ContainsFunc(o.Columns, func(c Column) bool { return c.Field == col.Field }) {
			p.bad("%s has the column %q twice", where, col.Field)
		}
		if col.Head == "" {
			col.Head = strings.ToUpper(col.Field)
		}
		switch col.As {
		case "":
			col.As = AsText
		case AsText, AsNumber, AsBytes, AsSeconds, AsTime:
		default:
			return nil, fmt.Sprintf("a column as %q", col.As)
		}
		o.Columns = append(o.Columns, col)
	}
	if len(o.Columns) == 0 {
		p.bad("%s has an output without columns", where)
	}
	return o, ""
}

// reservedNames are words an extension cannot be named, beside the first
// words of nestbox's own commands: words nestbox uses in another place of a
// command line, and words kept for its own commands.
var reservedNames = []string{"all", "help", "hook", "keeper", "mcp", "switch", "warden", "version",
	"accounts", "agent", "api", "extension", "extensions", "hosts", "message", "notify", "run", "runs", "run-guard",
	"schedule", "source", "sources"}

// Reserved says whether name is a word no extension can be named, builtin
// being the first words of nestbox's own commands.
func Reserved(name string, builtin []string) bool {
	return slices.Contains(reservedNames, name) || slices.Contains(builtin, name)
}

// Messages is what an extension does with messages.
type Messages struct {
	// Send says in one line what it sends; "" when it only replies.
	Send string `json:"send"`
	// Subscribe is what it takes; of the entries that match an item the first
	// is run.
	Subscribe []Take `json:"subscribe"`
}

// messages reads the manifest's messages.
func (p *parser) messages(raw json.RawMessage) *Messages {
	top, unknown := p.object(raw, "messages", "send", "subscribe")
	if top == nil {
		return nil
	}
	for _, k := range unknown {
		p.unknown("the field %q of messages", k)
	}
	m := &Messages{}
	if raw, ok := top["send"]; ok {
		m.Send = strings.Join(strings.Fields(p.text(raw, "messages.send")), " ")
	}
	for i, raw := range p.list(top["subscribe"], "messages.subscribe") {
		m.Subscribe = append(m.Subscribe, p.take(raw, i))
	}
	if m.Send == "" && len(m.Subscribe) == 0 && len(unknown) == 0 {
		p.bad("messages has neither send, one line that says what the extension sends, nor subscribe, what it takes")
	}
	return m
}

// QueryTimeout ends a query that gives no time of its own.
//
//nestbox:fixed ext_query_timeout
const QueryTimeout = 2 * time.Minute

// Limit is how long a command may run: a query its own time or the usual one,
// another command as long as it takes.
func (c Command) Limit() time.Duration {
	switch {
	case c.Kind != Query:
		return 0
	case c.Timeout > 0:
		return c.Timeout
	}
	return QueryTimeout
}
