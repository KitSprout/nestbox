package api

import "time"

// Fixed values that a front end and the warden share.
const (
	// AnswerWait is how long a command waits for the warden's answer once the
	// request is sent. The warden answers in moments, so a longer silence means
	// its loop is stalled, and the command says so instead of waiting for ever.
	//
	//nestbox:fixed cli_answer_wait
	AnswerWait = 30 * time.Second
	// OnlineWait is how long a started service may take to come online: before
	// it counts as down, before its start options or its version fall back,
	// before the next one of several restarts anyway, and at the end of an
	// install.
	//
	//nestbox:fixed online_wait
	OnlineWait = 3 * time.Minute
	// ServedMax is how long a folder that Claude Code refuses as already served
	// counts as starting. It lets a folder go within minutes; one refused for
	// longer is served by something else, and counts as any other failed start.
	//
	//nestbox:fixed served_max
	ServedMax = 15 * time.Minute
	// TurnTextMax is the most characters a hook returns to the model: Claude
	// Code saves a larger output to a file and shows only a preview.
	//
	//nestbox:fixed turn_text_max
	TurnTextMax = 9000
	// HookTimeout is Claude Code's limit on a hook entry, which the plugin's
	// entries set.
	//
	//nestbox:fixed hook_timeout
	HookTimeout = 5 * time.Second
	// HookTimeoutSessionStart is that limit for SessionStart.
	//
	//nestbox:fixed hook_timeout_session_start
	HookTimeoutSessionStart = 10 * time.Second
	// WakeTimeout is that limit for the hook that waits for something that is to begin a
	// turn: below 2^31 milliseconds, past which a timer can fire at once.
	//
	//nestbox:fixed wake_timeout
	WakeTimeout = 24 * 24 * time.Hour
	// DisplayHookWait is how long the hook of a text that Claude Code is about to
	// show takes at most, which is that limit for its entry too: nothing is shown
	// of the text before.
	//
	//nestbox:fixed display_hook_wait
	DisplayHookWait = time.Second
)
