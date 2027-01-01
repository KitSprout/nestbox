package cli

import (
	"slices"
	"strings"

	"nestbox/internal/cli/console"
)

// Removed is a command form that no longer exists and the form that took its
// place. There are no aliases: the old form is answered with one line naming
// the new one, exit code 2, and nothing is sent to the warden.
type Removed struct {
	// Words are the command words the old form starts with.
	Words []string
	// Flag, when set, makes the old form the words plus this option
	// (backup --now); the command named by Words alone still exists.
	Flag string
	// Anywhere says that the option makes it the old form after the arguments too.
	Anywhere bool
	// Valued are options of the command that take the next word as their value, which is
	// then no old option.
	Valued []string
	// Arg, when set, makes the old form the command with a positional
	// argument, which the command no longer takes (logs <name>).
	Arg bool
	// Now is the new form, as it is written in a synopsis.
	Now string
}

// removedForms is the one table of removed forms. A form is added here when
// its command is moved, never declared again beside the new one.
var removedForms = []Removed{
	{Words: []string{"changes", "list"}, Now: "nestbox changes"},
	{Words: []string{"changes", "status"}, Now: "nestbox changes show <id>"},
	{Words: []string{"settings", "show"}, Now: "nestbox settings [--folder <name>]"},
	{Words: []string{"settings"}, Flag: "keys", Now: "nestbox settings keys"},
	{Words: []string{"set"}, Now: "nestbox settings set <key> <value>"},
	{Words: []string{"claude-set"}, Now: claudeSet},
	{Words: []string{"settings", "claude-set"}, Now: claudeSet},
	{Words: []string{"settings", "set"}, Flag: "user", Anywhere: true, Valued: setValued, Now: "nestbox settings set --claude user <key path> <operation>"},
	{Words: []string{"settings", "set"}, Flag: "entry", Anywhere: true, Valued: setValued, Now: "nestbox settings set --claude entry <key path> <operation>"},
	{Words: []string{"settings", "set"}, Flag: "shared", Anywhere: true, Valued: setValued, Now: "nestbox settings set --claude shared --folder <name> <key path> <operation>"},
	{Words: []string{"update", "run"}, Now: "nestbox update"},
	{Words: []string{"update"}, Flag: "now", Now: "nestbox update"},
	{Words: []string{"update"}, Flag: "mode", Now: "nestbox settings set update.claude auto|off"},
	{Words: []string{"backup"}, Flag: "now", Now: "nestbox backup run"},
	{Words: []string{"restore"}, Now: "nestbox backup restore <address-or-id> | --folder <name> [--to <path>]"},
	{Words: []string{"login", "status"}, Now: "nestbox login"},
	{Words: []string{"context"}, Now: "nestbox sessions <address-or-id>"},
	{Words: []string{"api", "send"}, Flag: "id", Anywhere: true, Valued: sendValued, Now: "nestbox api send --extension <name> --source-msg-id <own-id>"},
	{Words: []string{"api", "send"}, Flag: "expires", Anywhere: true, Valued: sendValued, Now: "nestbox api send --extension <name> --expires-at <time>"},
	{Words: []string{"logs"}, Arg: true, Now: "nestbox logs --folder <name>"},
}

// claudeSet is how one setting of Claude Code's is written.
const claudeSet = "nestbox settings set --claude user|entry|local|shared [--folder <name>] <key path> <operation>"

var setValued = []string{"--claude", "--folder", "--add", "--drop"}

var sendValued = []string{"--text", "--title", "--to", "--reply-to", "--label", "--from", "--group", "--extension"}

// RemovedForms gives the table, for a test that every new form exists.
func RemovedForms() []Removed { return append([]Removed(nil), removedForms...) }

// movedTo finds the removed form a command line starts with, before it is
// read as a command. A form that depends on an argument (Arg) is found by the
// command itself, once its arguments are read.
func movedTo(args []string) (Removed, bool) {
	words := 0
	for words < len(args) && !strings.HasPrefix(args[words], "-") {
		words++
	}
	for _, f := range removedForms {
		if f.Arg || words < len(f.Words) || !slices.Equal(args[:len(f.Words)], f.Words) {
			continue
		}
		if f.Flag == "" {
			return f, true
		}
		if words != len(f.Words) && !f.Anywhere {
			continue // the option of another command
		}
		rest := args[len(f.Words):]
		for i, a := range rest {
			if a == "--" {
				break
			}
			if i > 0 && slices.Contains(f.Valued, rest[i-1]) {
				continue
			}
			if a == "--"+f.Flag || strings.HasPrefix(a, "--"+f.Flag+"=") {
				return f, true
			}
		}
	}
	return Removed{}, false
}

// movedArg finds the removed form of a command that took an argument.
func movedArg(command string) (Removed, bool) {
	for _, f := range removedForms {
		if f.Arg && strings.Join(f.Words, " ") == command {
			return f, true
		}
	}
	return Removed{}, false
}

// old is how the removed form is named in the answer.
func (f Removed) old() string {
	s := "nestbox " + strings.Join(f.Words, " ")
	switch {
	case f.Flag != "":
		s += " --" + f.Flag
	case f.Arg:
		s += " <argument>"
	}
	return s
}

// ownWords are the first words of the declared commands and of the removed
// forms, each once.
func ownWords(t *console.Table) []string {
	var out []string
	add := func(w string) {
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	for _, c := range t.Cmds {
		add(c.Words[0])
	}
	for _, f := range removedForms {
		add(f.Words[0])
	}
	return out
}
