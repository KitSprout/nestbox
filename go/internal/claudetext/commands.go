package claudetext

import (
	"slices"
	"strings"

	"nestbox/internal/pattern"
)

// CommandNames are the built-in names of Claude Code's own commands: those
// that claude --help lists and those known that it leaves out (bridge, daemon,
// edit-memory-settings, project, rc, remote, remote-control, sandbox,
// self-hosted-agent-proxy, self-hosted-runner, sync, workspace-trust). Sorted.
var CommandNames = []string{"accept-program", "agents", "attach", "auth", "auto-mode", "bridge", "daemon", "doctor", "edit-memory-settings",
	"gateway", "import", "install", "kill", "logs", "mcp", "plugin", "plugins", "project", "purge", "rc", "remote", "remote-control",
	"respawn", "rm", "sandbox", "self-hosted-agent-proxy", "self-hosted-runner", "setup-token", "stop", "sync", "ultrareview", "update", "upgrade",
	"workspace-trust"}

// firstWordOnly are those of CommandNames that are commands as the first word
// alone: behind an option Claude Code 2.1.358 takes them for a message, and its
// help does not tell them from the others.
var firstWordOnly = []string{"attach", "bridge", "daemon", "kill", "logs", "remote", "respawn", "rm", "self-hosted-agent-proxy",
	"self-hosted-runner", "stop", "sync"}

// commandEntry is an entry of a commands section without its indentation: the
// name, with its aliases, its arguments, and the description when it is on the
// same line.
var commandEntry = pattern.Late(`^([a-z][a-z0-9-]*(?:\|[a-z][a-z0-9-]*)*)(?: (?:\[[^\]]*\]|<[^>]*>))*(  +\S.*)?$`)

// ParseCommands reads the names of the commands that a claude --help lists,
// sorted, each alias as a name of its own. A false name would take a user's
// first message for a command, so only the entries of a section headed
// "...commands:" count (slash commands are none), up to the next line at the
// margin, at the indentation of its first line, and only in the form of an
// entry. One without a description is not read.
func ParseCommands(text string) []string {
	lines := strings.Split(string(StripANSI([]byte(text))), "\n")
	var names []string
	in, indent := false, ""
	isEntry := func(s string) bool { m := commandEntry().FindStringSubmatch(s); return m != nil && m[2] != "" }
	for i, line := range lines {
		line = strings.TrimRight(line, " \t")
		entry := strings.TrimLeft(line, " \t")
		lead := line[:len(line)-len(entry)]
		switch {
		case line == "":
		case lead == "" && strings.HasSuffix(strings.ToLower(line), "commands:"):
			in, indent = !strings.Contains(strings.ToLower(line), "slash"), ""
		case lead == "":
			in = in && indent == "" && !strings.HasSuffix(line, ":")
		case in:
			if indent == "" {
				indent = lead
			}
			m := commandEntry().FindStringSubmatch(entry)
			// Without a description on its line, it stands below, deeper; an entry
			// there says that this is the title of a group.
			if lead == indent && m != nil && (m[2] != "" || i+1 < len(lines) && deeper(lines[i+1], indent) &&
				!isEntry(strings.TrimSpace(lines[i+1]))) {
				names = append(names, strings.Split(m[1], "|")...)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// deeper tells whether the line has text indented further than indent.
func deeper(line, indent string) bool {
	rest, ok := strings.CutPrefix(line, indent)
	return ok && strings.TrimLeft(rest, " \t") != rest && strings.TrimSpace(rest) != ""
}

// What an option of claude takes of the words after it.
type takes int

const (
	noValue   takes = iota
	oneValue        // <x>: the next word, whatever it is
	mayValue        // [x]: the next word, unless it begins with a dash
	allValues       // <x...>: the words up to one that begins with a dash
)

// claudeOptions are the options of claude and what each takes, as the help of
// 2.1.358 shows them, with --rc and --max-turns, which it leaves out.
var claudeOptions = map[string]takes{
	"--add-dir": allValues, "--agent": oneValue, "--agents": oneValue, "--allow-account-switch": noValue,
	"--allow-dangerously-skip-permissions": noValue, "--allowedTools": allValues, "--allowed-tools": allValues,
	"--append-system-prompt": oneValue, "--autocompact": oneValue, "--ax-screen-reader": noValue, "--bg": noValue,
	"--background": noValue, "--bare": noValue, "--betas": allValues, "--brief": noValue, "--chrome": noValue,
	"--cloud": mayValue, "-c": noValue, "--continue": noValue, "--dangerously-skip-permissions": noValue,
	"-d": mayValue, "--debug": mayValue, "--debug-file": oneValue, "--desktop": noValue,
	"--disable-slash-commands": noValue, "--disallowedTools": allValues, "--disallowed-tools": allValues,
	"--effort": oneValue, "--environment": oneValue, "--exclude-dynamic-system-prompt-sections": noValue,
	"--fallback-model": oneValue, "--file": allValues, "--fork-session": noValue, "--forward-subagent-text": noValue,
	"--from-pr": mayValue, "-h": noValue, "--help": noValue, "--ide": noValue, "--include-hook-events": noValue,
	"--include-partial-messages": noValue, "--input-format": oneValue, "--json-schema": oneValue,
	"--max-budget-usd": oneValue, "--max-turns": oneValue, "--mcp-config": allValues, "--model": oneValue,
	"-n": oneValue, "--name": oneValue, "--no-chrome": noValue, "--no-session-persistence": noValue,
	"--output-format": oneValue, "--permission-mode": oneValue, "--permission-prompts": oneValue,
	"--plugin-dir": oneValue, "--plugin-url": oneValue, "-p": noValue, "--print": noValue,
	"--prompt-suggestions": mayValue, "--rc": mayValue, "--remote-control": mayValue,
	"--remote-control-session-name-prefix": oneValue, "--replay-user-messages": noValue, "--restricted": noValue,
	"-r": mayValue, "--resume": mayValue, "--safe-mode": noValue, "--session-id": oneValue,
	"--setting-sources": oneValue, "--settings": oneValue, "--strict-mcp-config": noValue,
	"--system-prompt": oneValue, "--system-prompt-snapshot": oneValue, "--teleport": mayValue, "--tmux": noValue,
	"--tools": allValues, "--verbose": noValue, "-v": noValue, "--version": noValue, "-w": mayValue,
	"--worktree": mayValue,
}

// RunsCommand tells whether Claude Code runs a command for these arguments:
// the first one is one of names, or the first word that is neither an option nor
// an option's value is a built-in name that counts there too. Behind an option
// that is not known, a group of short ones or a "--", none is told.
func RunsCommand(args, names []string) bool {
	i, ok := firstWord(args)
	switch {
	case !ok:
		return false
	case i == 0:
		return slices.Contains(names, args[0])
	}
	return slices.Contains(CommandNames, args[i]) && !slices.Contains(firstWordOnly, args[i])
}

// firstWord is the place of the first word that is neither an option nor an
// option's value. Without ok i is the place of an option that is not known, behind
// which none can be told, or the end where there is none.
func firstWord(args []string) (i int, ok bool) {
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") {
			return i, true
		}
		name, _, joined := strings.Cut(args[i], "=")
		t, known := claudeOptions[name]
		if !known {
			return i, false
		}
		word := func() bool { return i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") }
		switch {
		case joined: // --name=value takes no more
		case t == oneValue:
			i++
		case t == mayValue && word():
			i++
		case t == allValues:
			for word() {
				i++
			}
		}
	}
	return len(args), false
}
