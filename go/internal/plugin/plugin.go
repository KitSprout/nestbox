// Package plugin is nestbox inside sessions: the plugin each nestbox
// version writes for the services to load (the hook entries, the tool
// process, the help skill), the session-start and turn-start text the hook
// program asks the warden for, and the health of the hook program.
package plugin

import (
	"context"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/decl"
	"nestbox/internal/events"
)

// Name is the module's name.
const Name = "plugin"

// Operations of the hook program's requests for text, the arguments and the
// reply they share. The hook program sends the hook's own id for the
// request, Claude Code's session id, and the event; it brings back the
// reply's context as the text the model reads and the title, when there is
// one, for the session.
const (
	OpSessionStartText = "hook_session_start_text"
	OpTurnText         = "hook_turn_text"
	OpAnswerText       = "hook_answer_text"
)

// TextArgs are the arguments of every text request.
type TextArgs struct {
	Event        string `json:"event"`
	ID           string `json:"id"`
	LocalSession string `json:"session_id,omitempty"`
}

// TextReply is the answer to every text request.
type TextReply struct {
	Context string `json:"context"`
	Title   string `json:"title,omitempty"`
}

// The values fixed for hook health and the text.
const (
	// recheckInterval is how often the self-test and the debug-log checks run.
	recheckInterval = 60 * time.Second
	// selfTestFailLimit is how many self-test failures in a row mark every
	// service on that version.
	selfTestFailLimit = 3
	// turnTextMax is the most characters a hook returns to the model: Claude
	// Code saves a larger output to a file and shows a preview.
	turnTextMax = hooktext.TurnTextMax
)

// The hook events the text requests answer.
const (
	eventSessionStart = decl.HookSessionStart
	eventTurnStart    = decl.HookUserPromptSubmit
	eventAnswer       = decl.HookPostToolUse
)

var (
	codeHookBroken = events.Define("hook_broken", events.Action, events.PerFolder(), events.Brief("hook broken"),
		events.Says("", "The hook program does not run ({why}), so events and messages do not reach its sessions.",
			"Run 'nestbox restart {folder}' to start it again."),
		events.Doc("A service's hook program does not run; its sessions keep working as plain Claude Code, but nestbox's events, messages and busy tracking do not reach them. nestbox checks every minute and closes it when the hook program runs again; restarting the folder loads its plugin anew."))
	codeHookRecovered = events.Define("hook_recovered", events.Record, events.PerFolder(), events.Brief("hook back"),
		events.Says("", "The hook program runs again ({how}).", ""),
		events.Doc("A service's hook program runs again."))
)

var limits = []decl.Limit{
	{Name: "text_relay_depends_on_model",
		Text: "The events listed at the start of a session reach the user only when the model relays them in " +
			"its first reply, which the phone app does not show by itself; the events stay findable by status and " +
			"the events tool."},
}

// Option tunes a Module; the options are for tests.
type Option func(*Module)

// WithSelfTest replaces the self-test: it runs the check of the plugin in dir
// and returns nil when the hook program answers.
func WithSelfTest(f func(ctx context.Context, dir string) error) Option {
	return func(m *Module) {
		m.selfTest = func(ctx context.Context, dir string, _ bool) error { return f(ctx, dir) }
	}
}

// Module is the plugin module.
type Module struct {
	clk      clock.Clock
	selfTest func(ctx context.Context, dir string, warm bool) error

	// State below belongs to the loop.
	c       core.Core
	started time.Time
	health  health
}

// New returns the plugin module.
func New(opts ...Option) *Module {
	m := &Module{clk: clock.Real()}
	m.selfTest = func(ctx context.Context, dir string, first bool) error {
		if first {
			warm(ctx, m.clk, m.c.Log(), dir)
		}
		return selfTest(ctx, m.clk, m.c.Log(), dir, hookTimeout)
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

func (m *Module) Name() string { return Name }

func (m *Module) Declare(d *decl.Decl) {
	d.Op(decl.Op{Name: OpSessionStartText, Kind: decl.HookRequest, Args: TextArgs{}, Reply: TextReply{},
		Doc: "Give the text a new session starts with: its address, the open events and what else is due."},
		decl.Op{Name: OpTurnText, Kind: decl.HookRequest, Args: TextArgs{}, Reply: TextReply{},
			Doc: "Give the text a turn starts with: the messages that arrived for the session."},
		decl.Op{Name: OpAnswerText, Kind: decl.HookRequest, Args: TextArgs{}, Reply: TextReply{},
			Doc: "Give the text that follows the answer to a question: the messages that wait, where the answer to nestbox's own question brings them in."})
	d.Code(codeHookBroken, codeHookRecovered)
	d.Limit(limits...)
	d.HookEvent(hookEvents...)
}

func (m *Module) Start(c core.Core) error {
	m.c, m.started = c, c.Now()
	m.ensurePlugin()
	m.startText()
	m.startHealth()
	return nil
}
