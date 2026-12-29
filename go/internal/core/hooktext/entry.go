package hooktext

// Shell is the executable every hook entry runs: it turns any ending of the hook
// program but 0 into 1, so Claude Code never sees 2 (which it takes as "block").
const Shell = "/bin/sh"

// shellLine is the shell's script. The executable and the event follow it as $0
// and $1, so a path with spaces needs no quoting.
const shellLine = `"$0" hook "$1" || exit 1`

// EntryArgs are the arguments the shell gets for one event's entry: the script,
// then nestbox's executable and the event.
func EntryArgs(exe, event string) []string { return []string{"-c", shellLine, exe, event} }
