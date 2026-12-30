package claudeways

import (
	"nestbox/internal/claudeway"
	"nestbox/internal/claudeway/asking"
	"nestbox/internal/claudeway/waiters"
)

// Host is Claude Code as the way reaches it.
type Host = asking.Host

// The module, and what the tests give it in place of Claude Code and of the processes.
var (
	New         = claudeway.New
	WithHost    = claudeway.WithHost
	WithParents = claudeway.WithParents
)

// What the hooks ask and report.
const (
	OpDelivered = claudeway.OpDelivered
	OpNotice    = claudeway.OpNotice
	OpWait      = waiters.Op
	First       = claudeway.First
	Only        = claudeway.Only
)

type (
	DeliveredArgs = claudeway.DeliveredArgs
	NoticeArgs    = claudeway.NoticeArgs
	NoticeReply   = claudeway.NoticeReply
	WaitArgs      = waiters.Args
	WaitReply     = waiters.Reply
)

// The texts that a session is given.
const (
	Ignore     = asking.Ignore
	Delivered  = asking.Delivered
	Opened     = asking.Opened
	Joined     = asking.Joined
	NoDelivery = asking.NoDelivery
	Elsewhere  = asking.Elsewhere
)
