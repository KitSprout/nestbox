package app

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/changes"
	"nestbox/internal/cli"
	"nestbox/internal/decl"
	"nestbox/internal/docgen"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
)

// words splits a command line as a shell does: at spaces, but not inside
// single or double quotes, which are taken off.
func words(line string) []string {
	var out []string
	var cur strings.Builder
	quote, open := rune(0), false
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '"' || r == '\'':
			quote, open = r, true
		case r == ' ':
			if open || cur.Len() > 0 {
				out = append(out, cur.String())
			}
			cur.Reset()
			open = false
		default:
			cur.WriteRune(r)
		}
	}
	if open || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func allCommands() []decl.Command {
	var out []decl.Command
	for _, d := range programDecls() {
		out = append(out, d.Commands()...)
	}
	return out
}

// Every example is a command line the program takes: it names the command it
// belongs to, with options and arguments that command has.
func TestEveryExampleIsACommandLineTheProgramTakes(t *testing.T) {
	setup := func(string, cli.SetupOptions) (int, string, error) { return api.ExitOK, "", nil }
	for _, c := range allCommands() {
		for _, e := range c.Examples {
			var out, errOut bytes.Buffer
			code := cli.Run(cli.Env{Decls: programDecls(), Client: &recordingClient{}, Stdout: &out, Stderr: &errOut, Terminal: true,
				Zone: time.UTC, Setup: setup, OutDir: t.TempDir(), Layout: layout.Layout{Data: t.TempDir()}}, words(e.Line)[1:])
			if code == api.ExitUsage {
				t.Errorf("%s\n%s", e.Line, errOut.String())
			}
		}
	}
}

// inBackquotes finds the code words of a details text.
var inBackquotes = regexp.MustCompile("`([^`]+)`")

// Every example of a settings key is a value the key takes, described in one
// sentence, and a command line the program takes.
func TestEverySettingsExampleIsAValueItsKeyTakes(t *testing.T) {
	for _, d := range programDecls() {
		for _, k := range d.Keys() {
			for _, e := range k.Examples() {
				args := words(e.Line)
				value := args[4]
				if value == "--add" { // one item of a list
					value = "[" + args[5] + "]"
				}
				if _, err := settings.ParseText(k, value); value != "" && err != nil {
					t.Errorf("%s: %v", e.Line, err)
				}
				if args[3] != k.Name() || !strings.HasSuffix(e.Doc, ".") || strings.Contains(e.Doc, ". ") {
					t.Errorf("%s: the line names another key, or %q is not one sentence", e.Line, e.Doc)
				}
				var out, errOut bytes.Buffer
				if code := cli.Run(cli.Env{Decls: programDecls(), Client: &recordingClient{}, Stdout: &out, Stderr: &errOut,
					Terminal: true, Zone: time.UTC}, args[1:]); code == api.ExitUsage {
					t.Errorf("%s\n%s", e.Line, errOut.String())
				}
			}
		}
	}
}

// Every example of Claude Code's own settings is a command line the program
// takes.
func TestEveryClaudeCodeExampleIsACommandLineTheProgramTakes(t *testing.T) {
	for _, e := range docgen.ClaudeExamples() {
		var out, errOut bytes.Buffer
		c := &recordingClient{}
		code := cli.Run(cli.Env{Decls: programDecls(), Client: c, Stdout: &out, Stderr: &errOut, Terminal: true, Zone: time.UTC},
			words(e.Line)[1:])
		if code == api.ExitUsage || len(c.reqs) == 0 || c.reqs[0].Op != changes.KindClaudeSetting {
			t.Errorf("%s\n%s", e.Line, errOut.String())
		}
	}
}

// Every command, settings key and event code a details text names exists,
// and an option it names alone is one of its command's.
func TestTheDetailsNameOnlyWhatExists(t *testing.T) {
	var names, keys, codes []string
	details := map[string]string{}
	flags := map[string][]decl.Flag{}
	passes := map[string]bool{} // commands whose words are another program's
	for _, c := range allCommands() {
		names = append(names, c.Name)
		passes["nestbox "+c.Name] = c.PassArgs
		details["nestbox "+c.Name], flags["nestbox "+c.Name] = c.Details, c.Flags
	}
	groups := map[string]bool{}
	for _, d := range programDecls() {
		for _, k := range d.Keys() {
			keys = append(keys, k.Name())
			details[k.Name()] = k.Details()
			groups[strings.Split(k.Name(), ".")[0]] = true
		}
		for _, c := range d.Codes() {
			codes = append(codes, c.Name())
		}
	}
	for of, text := range details {
		if strings.Count(text, "`")%2 != 0 {
			t.Errorf("%s: a backquote is left open", of)
		}
		for _, p := range strings.Split(text, "\n\n") {
			if text != "" && (strings.TrimSpace(p) != p || !strings.HasSuffix(p, ".")) {
				t.Errorf("%s: a paragraph is not whole sentences: %q", of, p)
			}
		}
		for _, m := range inBackquotes.FindAllStringSubmatch(text, -1) {
			w := m[1]
			head, _, dotted := strings.Cut(w, ".")
			switch {
			case strings.HasPrefix(w, "nestbox "):
				cmd, opts, _ := strings.Cut(strings.TrimPrefix(w, "nestbox "), " -")
				if !slices.Contains(names, cmd) {
					t.Errorf("%s: there is no command %q", of, w)
				} else if opts != "" && !passes["nestbox "+cmd] && !slices.ContainsFunc(flags["nestbox "+cmd], func(f decl.Flag) bool { return strings.TrimPrefix(opts, "-") == f.Name }) {
					t.Errorf("%s: %q has an option the command lacks", of, w)
				}
			case strings.HasPrefix(w, "--"):
				if !passes[of] && !slices.ContainsFunc(flags[of], func(f decl.Flag) bool { return "--"+f.Name == w }) {
					t.Errorf("%s has no option %s", of, w)
				}
			case strings.HasSuffix(w, ".toml"):
			case dotted && groups[head] && !slices.Contains(keys, w):
				t.Errorf("%s: there is no settings key %q", of, w)
			case !dotted && strings.Contains(w, "_") && !slices.Contains(codes, w) && !slices.Contains(refusals, w):
				t.Errorf("%s: there is no event %q", of, w)
			}
		}
	}
}

// refusals are the words with an underscore that details name and that are
// not events: reasons a message is refused for, and what an item of a delivery list can
// say.
var refusals = []string{"target_unknown", "needs_action", "next_turn", "ask_first", "folded_line", "content = \"one_line\""}

// Every group of settings keys has its introduction, and none is left over
// from keys that are gone.
func TestEveryGroupOfSettingsIsIntroduced(t *testing.T) {
	files, err := docgen.Files(programDecls(), expectedOutput)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(files["settings.md"], "\n\n\n\n") {
		t.Error("a group in settings.md has no introduction")
	}
}
