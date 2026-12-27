// Package claudecli runs the Claude Code executable for nestbox's own needs:
// the version it reports, the options its remote-control help lists, the
// login status, the account's usage read through a fresh start asked for
// the data behind /usage, and the login renewal on a pseudo-terminal. What
// Claude Code prints is read with claudetext; the table of the features each
// version has is kept here.
//
// Every run uses an absolute executable path, never a lookup in PATH, starts
// the executable as the leader of its own process group and ends the whole
// group when the run is over or its time limit, measured on the injected
// clock, has passed, so nothing it started is left behind.
package claudecli
