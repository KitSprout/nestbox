// Package reportdoc is the report of the host: what an extension that asks
// for it is given, and what nestbox report prints. Each part is given by the
// module that keeps it, through the core.
package reportdoc

import (
	"context"
	"errors"
	"time"
)

// Schema is the version of the report's form, and Kind its kind, by which a
// program tells it from an item of the inbox.
const (
	Schema = 1
	Kind   = "report"
)

// States of a part.
const (
	OK          = "ok"
	Off         = "off"         // its record or its count is turned off
	Unavailable = "unavailable" // it could not be read
)

// Report is the whole of it.
type Report struct {
	Schema     int             `json:"schema" doc:"the version of this form"`
	Kind       string          `json:"kind" doc:"report"`
	Since      string          `json:"since" doc:"where the period begins" is:"time"`
	Until      string          `json:"until" doc:"where it ends" is:"time"`
	Every      *string         `json:"every" doc:"live, with each reading of the usage, or the interval the extension is given it at, such as 1h; null when it was asked for"`
	TimeZone   string          `json:"time_zone" doc:"the host's time zone, which a day is in"`
	Host       Host            `json:"host" doc:"the host it is of"`
	Logins     Part[Login]     `json:"logins" doc:"the logins the other parts name"`
	Usage      Part[Usage]     `json:"usage" doc:"the usage readings: the newest one before the period, then each that differs from the one before it, and the newest"`
	Tokens     Part[Tokens]    `json:"tokens" doc:"the tokens used by each hour, login and model; a live report has the hour under way too, which the next one has again"`
	FolderDays Part[FolderDay] `json:"folder_days" doc:"each folder's days that the period touches"`
}

// Host is the installation the report is of.
type Host struct {
	ID         string     `json:"id" doc:"a random id that names this installation and stays when the host is renamed"`
	Name       string     `json:"name" doc:"the host's name"`
	System     string     `json:"system" doc:"macos, linux, ha-addon or unraid"`
	User       string     `json:"user" doc:"the system user nestbox runs as"`
	Nestbox    string     `json:"nestbox" doc:"nestbox's version"`
	ClaudeCode *string    `json:"claude_code" doc:"the version of Claude Code the services use"`
	Login      *HostLogin `json:"login" doc:"the login the services use; null while none was read"`
}

// HostLogin is the login in use.
type HostLogin struct {
	ID      *string `json:"id" doc:"its short name, as the other parts give it"`
	State   string  `json:"state" doc:"valid, invalid or unknown"`
	Expires Window  `json:"expires" doc:"the span in which it ends"`
}

// Window is the span in which a login ends.
type Window struct {
	Earlier string `json:"earlier" doc:"the earliest time" is:"time or unknown"`
	Later   string `json:"later" doc:"the latest time" is:"time or unknown"`
}

// Part is one part of the report.
type Part[T any] struct {
	State  string  `json:"state" doc:"ok, off (it is turned off) or unavailable (it could not be read)"`
	Reason *string `json:"reason" doc:"why it could not be read, as a code"`
	Rows   []T     `json:"rows" doc:"its rows"`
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
	Login        string  `json:"login" doc:"its short name"`
	Email        *string `json:"email" doc:"the account's e-mail address"`
	Organization *string `json:"organization" doc:"the organisation's name"`
	Plan         *string `json:"plan" doc:"the plan, as Claude Code names it, by the newest recorded reading of its usage that says it; null without one, or while usage is not recorded"`
}

// Usage is one reading of a login's quotas. Its key is login and read_at.
type Usage struct {
	Login  *string `json:"login" doc:"the login's short name"`
	Plan   *string `json:"plan" doc:"the plan then, as Claude Code names it"`
	ReadAt string  `json:"read_at" doc:"when it was read" is:"time"`
	State  string  `json:"state" doc:"ok or unavailable"`
	Reason *string `json:"reason" doc:"why there are no figures"`
	Quotas []Quota `json:"quotas" doc:"the limits of the account"`
}

// Quota is one limit of an account.
type Quota struct {
	Kind     string   `json:"kind" doc:"Claude Code's name of the limit, such as session or weekly_all"`
	Scope    *string  `json:"scope" doc:"what it is limited to, such as a model"`
	Percent  *float64 `json:"percent" doc:"how much is used, 0 to 100"`
	ResetsAt *string  `json:"resets_at" doc:"when it starts again" is:"time"`
	Severity *string  `json:"severity" doc:"Claude Code's word for it, such as normal or warning"`
}

// Tokens is what the calls of an hour, a login and a model used. Its key is
// those three.
type Tokens struct {
	Hour         string  `json:"hour" doc:"the start of the hour" is:"time"`
	Login        *string `json:"login" doc:"the short name of the login the session was begun under; null when nothing says so"`
	Model        string  `json:"model" doc:"the model"`
	Calls        int64   `json:"calls" doc:"the calls to it"`
	Input        int64   `json:"input" doc:"the tokens sent, those of the cache left out"`
	Output       int64   `json:"output" doc:"the tokens it wrote"`
	CacheWrite5m int64   `json:"cache_write_5m" doc:"the tokens written to the cache for five minutes"`
	CacheWrite1h int64   `json:"cache_write_1h" doc:"the tokens written to the cache for an hour"`
	CacheRead    int64   `json:"cache_read" doc:"the tokens read from the cache"`
	// With a price missing it is null: a sum without that call would look whole.
	CostUSD *float64 `json:"cost_usd" doc:"an estimate of what the calls would cost at the API's present prices, in US dollars; no bill; null when a price is not known"`
}

// FolderDay is one folder's day. Its key is folder and day.
type FolderDay struct {
	Folder            string   `json:"folder" doc:"the folder's short name"`
	Day               string   `json:"day" doc:"the day in the host's time zone, as 2026-12-31"`
	Restarts          int      `json:"restarts" doc:"the service's restarts"`
	UnplannedRestarts int      `json:"unplanned_restarts" doc:"those after the service ended by itself or could not be reached; one that Claude Code refused for now, as after a change of how the service starts, is not counted"`
	OfflineSeconds    int64    `json:"offline_seconds" doc:"the time not online"`
	UnobservedSeconds int64    `json:"unobserved_seconds" doc:"the time nestbox or the host was not running, or the record was off, not in offline_seconds"`
	Versions          []string `json:"versions" doc:"the Claude Code versions that ran"`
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
