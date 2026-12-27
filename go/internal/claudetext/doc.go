// Package claudetext holds the texts of Claude Code that nestbox reads and that
// Claude Code does not promise: the lines of its output and of its debug logs,
// its exit codes, and lists copied from its documentation. It returns plain
// values, so that whoever reads a log or an output matches no text itself. What
// follows from a value is decided where it is used.
//
// It imports nothing of the program but the declarations, so every package may
// use it.
package claudetext
