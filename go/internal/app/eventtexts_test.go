package app

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/events"
)

// Sample values of an event's fields, for composing every wording.
const (
	sampleFolder = "samplefolder"
	sampleHost   = "samplehost"
	sampleTime   = "2026-12-16T12:57:00Z"
)

// declaredEventCodes are the program's event codes, each once.
func declaredEventCodes(t *testing.T) []*events.Code {
	t.Helper()
	var out []*events.Code
	seen := map[string]bool{}
	for _, d := range programDecls() {
		for _, c := range d.Codes() {
			ec, ok := c.(*events.Code)
			if !ok {
				t.Fatalf("the event code %s is not defined by the events package", c.Name())
			}
			if !seen[c.Name()] {
				seen[c.Name()] = true
				out = append(out, ec)
			}
		}
	}
	if len(out) < 40 {
		t.Fatalf("only %d event codes are declared", len(out))
	}
	return out
}

// sampleFields fills every part a form names: the folder and the host
// with their samples, a time with a time, the rest with its own name.
func sampleFields(f events.Form) map[string]string {
	fields := map[string]string{}
	for _, p := range f.Parts() {
		switch p {
		case "folder", "short":
			fields[p] = sampleFolder
		case "host":
			fields[p] = sampleHost
		default:
			fields[p] = "<" + p + ">"
		}
	}
	for _, p := range f.Parts() {
		if strings.Contains(f.What+f.ToDo, "{"+p+":time}") {
			fields[p] = sampleTime
		}
	}
	return fields
}

// quoted are the commands a text quotes for the reader to type back, where
// a name belongs.
var quoted = regexp.MustCompile(`'[^']*'`)

// Every event code declares its text, and no wording of it, filled with
// sample fields, names what its line already shows beside it: the folder of
// an event that belongs to a folder, the host, or the code itself. A
// command quoted for the reader to type back may name the folder. Each is a
// sentence: a capital or a name first, a full stop last, and what to do
// never without what happened.
func TestEveryEventTextNamesNeitherItsFolderNorItsHostNorItsCode(t *testing.T) {
	for _, c := range declaredEventCodes(t) {
		if len(c.Forms()) == 0 {
			t.Errorf("%s declares no text", c.Name())
			continue
		}
		for _, f := range c.Forms() {
			what, todo, err := c.Compose(f.Name, sampleFields(f), "")
			if err != nil {
				t.Errorf("%s: %v", c.Name(), err)
				continue
			}
			text := events.Compose(what, todo)
			bare := quoted.ReplaceAllString(text, "''")
			switch {
			case c.OfFolder() && strings.Contains(bare, sampleFolder):
				t.Errorf("%s (%q) names its folder: %q", c.Name(), f.Name, text)
			case strings.Contains(bare, sampleHost):
				t.Errorf("%s (%q) names the host: %q", c.Name(), f.Name, text)
			case strings.Contains(bare, c.Name()):
				t.Errorf("%s (%q) names its own code: %q", c.Name(), f.Name, text)
			}
			for _, s := range []string{what, todo} {
				if s != "" && !strings.HasSuffix(s, ".") {
					t.Errorf("%s (%q): %q has no full stop", c.Name(), f.Name, s)
				}
			}
			if first := []rune(what)[0]; what != "" && first >= 'a' && first <= 'z' && !strings.HasPrefix(what, "nestbox ") &&
				!strings.HasPrefix(what, "<") && !strings.HasPrefix(what, "disableRemoteControl ") {
				t.Errorf("%s (%q) does not start as a sentence: %q", c.Name(), f.Name, what)
			}
			// The colon that joins the two parts is the text's only one
			// outside a quoted command or a cause in parentheses.
			if todo != "" && strings.Contains(quoted.ReplaceAllString(todo, "''"), ": ") {
				t.Errorf("%s (%q): what to do holds a colon: %q", c.Name(), f.Name, todo)
			}
			if strings.Contains(text, "  ") || strings.Contains(text, "..") {
				t.Errorf("%s (%q): %q", c.Name(), f.Name, text)
			}
		}
	}
}

// nestboxCommand is a nestbox command a text quotes.
var nestboxCommand = regexp.MustCompile(`'(nestbox [^']*)'`)

// Every nestbox command an event's text quotes is a declared command with
// declared options, and every command it names after run is quoted.
func TestEveryCommandAnEventTextNamesIsADeclaredCommandForm(t *testing.T) {
	commands := map[string]decl.Command{}
	for _, d := range programDecls() {
		for _, c := range d.Commands() {
			commands[c.Name] = c
		}
	}
	n := 0
	for _, c := range declaredEventCodes(t) {
		for _, f := range c.Forms() {
			what, todo, err := c.Compose(f.Name, sampleFields(f), "")
			if err != nil {
				continue
			}
			text := events.Compose(what, todo)
			if strings.Contains(text, "run nestbox") || strings.Contains(text, "Run nestbox") {
				t.Errorf("%s (%q) names a command to run without quoting it: %q", c.Name(), f.Name, text)
			}
			for _, m := range nestboxCommand.FindAllStringSubmatch(text, -1) {
				n++
				words := strings.Fields(m[1])[1:]
				var cmd decl.Command
				found := false
				for k := len(words); k > 0 && !found; k-- {
					cmd, found = commands[strings.Join(words[:k], " ")]
				}
				if !found {
					t.Errorf("%s (%q) names %q, which is no declared command", c.Name(), f.Name, m[1])
					continue
				}
				for _, w := range words {
					if name, ok := strings.CutPrefix(w, "--"); ok && !slices.ContainsFunc(cmd.Flags, func(fl decl.Flag) bool { return fl.Name == name }) {
						t.Errorf("%s (%q): %q has no option --%s", c.Name(), f.Name, cmd.Name, name)
					}
				}
			}
		}
	}
	if n < 10 {
		t.Errorf("only %d commands are named by the event texts", n)
	}
}
