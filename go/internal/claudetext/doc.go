// Package claudetext holds the texts of Claude Code that nestbox reads and that
// Claude Code does not promise: the lines of its output and of its debug logs,
// what its commands answer, the records it keeps in files, the prompts it sends
// by itself, its exit codes, what tells one of its processes, and lists copied
// from its documentation. It returns plain values, so that whoever reads a log,
// an output or an answer matches no text itself. What follows from a value is
// decided where it is used.
//
// Each of them is registered in Patterns, with the version it was last seen in
// and what holds without it.
//
// It imports the declarations alone and stands low in the foundation, so that
// every reader above may use it.
package claudetext
