package extform

import (
	"nestbox/internal/decl"
)

// OpToolsList is the operation that gives a tool process its list of tools, and
// holds the answer back while the list is the one it has.
const OpToolsList = "tools_list"

// ToolsListArgs are its arguments.
type ToolsListArgs struct {
	Mark string `json:"mark,omitempty" doc:"the mark of the list the tool process has; the answer comes once the list is another"`
}

// ToolsListReply is its answer.
type ToolsListReply struct {
	Mark  string            `json:"mark" doc:"the mark of this list"`
	Tools []decl.ListedTool `json:"tools" doc:"the tools as Claude Code is given them"`
}
