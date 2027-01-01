// Package reportdoc is the report of the host: what an extension that asks
// for it is given, and what nestbox report prints. Each part is given by the
// module that keeps it, through the core.
package reportdoc

import (
	"context"
	"errors"
	"time"
)

// States of a part.
const (
	OK          = "ok"
	Off         = "off"         // its record or its count is turned off
	Unavailable = "unavailable" // it could not be read
)

// Report is the whole of it.
type Report struct {
	Since      string          // where the period begins
	Until      string          // where it ends
	Every      *string         // live, with each reading of the usage, or the interval the extension is given it at, such as 1h; null when it was asked for
	TimeZone   string          // the host's time zone, which a day is in
	Host       Host            // the host it is of
	Logins     Part[Login]     // the logins the other parts name
	Usage      Part[Usage]     // the usage readings: the newest one before the period, then each that differs from the one before it, and the newest
	Tokens     Part[Tokens]    // the tokens used by each hour, login and model; a live report has the hour under way too, which the next one has again
	FolderDays Part[FolderDay] // each folder's days that the period touches
}

// Host is the installation the report is of.
type Host struct {
	ID         string     // a random id that names this installation and stays when the host is renamed
	Name       string     // the host's name
	System     string     // macos, linux, ha-addon or unraid
	User       string     // the system user nestbox runs as
	Nestbox    string     // nestbox's version
	ClaudeCode *string    // the version of Claude Code the services use
	Login      *HostLogin // the login the services use; null while none was read
}

// HostLogin is the login in use.
type HostLogin struct {
	ID      *string // its short name, as the other parts give it
	State   string  // valid, invalid or unknown
	Expires Window  // the span in which it ends
}

// Window is the span in which a login ends.
type Window struct {
	Earlier string // the earliest time
	Later   string // the latest time
}

// Part is one part of the report.
type Part[T any] struct {
	State  string  // ok, off (it is turned off) or unavailable (it could not be read)
	Reason *string // why it could not be read, as a code
	Rows   []T     // its rows
}

// Given is a part that was read.
func Given[T any](rows []T) Part[T] {
	if rows == nil {
		rows = []T{}
	}
	return Part[T]{State: OK, Rows: rows}
}

// NotKept is a part whose record or count is turned off.
func NotKept[T any]() Part[T] { return Part[T]{State: Off, Rows: []T{}} }

// NotRead is a part that could not be read, for the reason, a code.
func NotRead[T any](reason string) Part[T] {
	return Part[T]{State: Unavailable, Reason: &reason, Rows: []T{}}
}

// Login is a login and whose it is. Its key is login.
type Login struct {
	Login        string  // its short name
	Email        *string // the account's e-mail address
	Organization *string // the organisation's name
	Plan         *string // the plan, as Claude Code names it, by the newest recorded reading of its usage that says it; null without one, or while usage is not recorded
}

// Usage is one reading of a login's quotas. Its key is login and read_at.
type Usage struct {
	Login  *string // the login's short name
	Plan   *string // the plan then, as Claude Code names it
	ReadAt string  // when it was read
	State  string  // ok or unavailable
	Reason *string // why there are no figures
	Quotas []Quota // the limits of the account
}

// Quota is one limit of an account.
type Quota struct {
	Kind     string   // Claude Code's name of the limit, such as session or weekly_all
	Scope    *string  // what it is limited to, such as a model
	Percent  *float64 // how much is used, 0 to 100
	ResetsAt *string  // when it starts again
	Severity *string  // Claude Code's word for it, such as normal or warning
}

// Tokens is what the calls of an hour, a login and a model used. Its key is
// those three.
type Tokens struct {
	Hour         string  // the start of the hour
	Login        *string // the short name of the login the session was begun under; null when nothing says so
	Model        string  // the model
	Calls        int64   // the calls to it
	Input        int64   // the tokens sent, those of the cache left out
	Output       int64   // the tokens it wrote
	CacheWrite5m int64   // the tokens written to the cache for five minutes
	CacheWrite1h int64   // the tokens written to the cache for an hour
	CacheRead    int64   // the tokens read from the cache
	// With a price missing it is null: a sum without that call would look whole.
	CostUSD *float64 // an estimate of what the calls would cost at the API's present prices, in US dollars; no bill; null when a price is not known
}

// FolderDay is one folder's day. Its key is folder and day.
type FolderDay struct {
	Folder            string   // the folder's short name
	Day               string   // the day in the host's time zone, as 2026-12-31
	Restarts          int      // the service's restarts
	UnplannedRestarts int      // those after the service ended by itself or could not be reached; one that Claude Code refused for now, as after a change of how the service starts, is not counted
	OfflineSeconds    int64    // the time not online
	UnobservedSeconds int64    // the time nestbox or the host was not running, or the record was off, not in offline_seconds
	Versions          []string // the Claude Code versions that ran
}

// Period is what a report covers.
type Period struct{ Since, Until time.Time }

// Parts is what the modules give at once; the tokens take time and are
// counted apart.
type Parts struct {
	Usage Part[Usage]
	// Plans are the logins' plans, by their short names.
	Plans      map[string]string
	FolderDays Part[FolderDay]
}

// Accounts is whose logins there are.
type Accounts struct {
	InUse *HostLogin
	Rows  []Login // every account there is something to say of
	// LoginOf is the short name of the login a call of the organisation (its
	// hash) was made with at a time; "" when it was never read.
	LoginOf func(organization string, at time.Time) string
	// Reason is why the accounts could not be read, a code; "" when they
	// were.
	Reason string
}

// Contributor fills in what its module keeps. It runs in the loop.
type Contributor func(p Period, out *Parts)

// Counted is a row of tokens before its login is known.
type Counted struct {
	Organization string // the hash of the organisation's id; "" when not known
	Tokens
}

// Count counts the tokens of the hours of a period. It runs in a worker.
type Count func(ctx context.Context) ([]Counted, error)

// ErrNoCounter is the error of a count when no module contributed one.
var ErrNoCounter = errors.New("no module counts the tokens")
