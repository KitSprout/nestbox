// Package view answers the queries of the settings: a folder's settings by
// file and in effect, the overview of the host with its folders, and the
// settings as the settings menu shows them. It changes nothing.
package view

import (
	"nestbox/internal/ccsettings"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
)

// Reader answers the queries, from the files at each request.
type Reader struct {
	c    core.Core
	loc  ccsettings.Locator
	own  OwnValue
	help func(folder string) *claudetext.Help
}

// OwnValue finds the file nestbox writes a Claude Code setting of a folder
// into, and what that file holds at its key. The path is "" when the file
// cannot be found; with a path, an error says that its content cannot be read.
type OwnValue func(folder, key string) (path string, own ccsettings.Value, err error)

// New returns a reader. help is the help of the Claude Code version a
// folder's service uses, nil while it is not known.
func New(c core.Core, loc ccsettings.Locator, own OwnValue, help func(folder string) *claudetext.Help) *Reader {
	return &Reader{c: c, loc: loc, own: own, help: help}
}

// ShowArgs are the arguments of the settings query.
type ShowArgs struct {
	Folder    string `json:"folder,omitempty"`
	Effective bool   `json:"effective,omitempty"`
	// JSON asks a tool call for the structure; it answers text without it.
	JSON bool `json:"json,omitempty"`
}
