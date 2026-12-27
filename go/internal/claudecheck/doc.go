// Package claudecheck checks one Claude Code executable: whether nestbox can use
// it, and what it can do, by its version, its help, what its login status gives
// and the texts in its program file. It stores nothing, and what follows from a
// verdict is its caller's, so an install without a warden uses it as the warden
// does.
package claudecheck
