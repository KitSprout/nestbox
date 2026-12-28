package decl

import "strings"

// toolWhoami is the one tool whose name is no noun and verb: it is the
// question a session asks about itself.
const toolWhoami = "whoami"

// ToolName is the name of the tool that does what the command does: the
// command's words, joined. A command of one word has its verb added, _list for
// a list, _show for one answer and _run for an action; an operation on a
// folder at the top level has the noun folder in front of it.
func (c Command) ToolName() string {
	words := strings.Fields(strings.ReplaceAll(c.Name, "-", "_"))
	switch {
	case len(words) != 1:
		return strings.Join(words, "_")
	case c.Group == "folders" && c.Name != c.Group:
		return "folder_" + words[0]
	case c.Kind != CommandQuery && c.Kind != CommandRead:
		return words[0] + "_run"
	case c.List != nil:
		return words[0] + "_list"
	}
	return words[0] + "_show"
}

// toolName finds a tool that names no command and does not say why, one that
// calls another operation than its command, and one whose name is not the one
// its command gives it or, without a command, does not begin with the noun of
// its group. The operation has the tool's name.
func (c *checker) toolName(t Tool) {
	if t.Op != t.Name {
		c.bad("tool %q: its operation %q has another name", t.Name, t.Op)
	}
	if t.Command == "" {
		if t.Alone == "" {
			c.bad("tool %q: it names no command and does not say why there is none", t.Name)
		}
		if t.Name != toolWhoami && !strings.HasPrefix(t.Name, t.Group+"_") {
			c.bad("tool %q: without a command its name begins with its group, %s_", t.Name, t.Group)
		}
		return
	}
	cmd, declared := c.commands[t.Command]
	switch {
	case t.Alone != "":
		c.bad("tool %q: it names the command %q and says that there is none", t.Name, t.Command)
	case !declared:
		c.bad("tool %q: command %q is not declared", t.Name, t.Command)
	case cmd.ToolName() != t.Name:
		c.bad("tool %q: by its command %q its name is %q", t.Name, t.Command, cmd.ToolName())
	case cmd.Op != t.Op:
		c.bad("tool %q: its command %q calls the operation %q", t.Name, t.Command, cmd.Op)
	}
}
