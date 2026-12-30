package reports

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/manifest/envelope"
)

// formOf is the report r with the id as an extension of the interface number reads it on
// standard input.
func formOf(r reportdoc.Report, id string, number int) ([]byte, error) {
	if number == 1 {
		return json.Marshal(r)
	}
	e, err := envelopeOf(r, id)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = envelope.Write(&out, e)
	return out.Bytes(), err
}

// envelopeOf is the report r with the id in the form of the contract.
func envelopeOf(r reportdoc.Report, id string) (envelope.Envelope, error) {
	body, err := enveloped(r)
	return envelope.Envelope{Type: envelope.TypeReport.Name, ID: id, Body: body}, err
}

// stateUnknown is the state of a part, or of a reading, that could not be read.
const stateUnknown = "unknown"

// enveloped is the report in the form of the contract. The parts come from the modules in
// the form of interface 1, which names an account by its id in the fields of a login;
// every service uses the one login that all share.
func enveloped(r reportdoc.Report) (*envelope.Report, error) {
	var bad error
	at := func(s string) (t envelope.Time) {
		when, err := time.Parse(time.RFC3339, s)
		if err != nil && bad == nil {
			bad = fmt.Errorf("the report cannot be written: %w", err)
		}
		return envelope.Time{Time: when.UTC()}
	}
	orNull := func(s *string) *envelope.Time {
		if s == nil {
			return nil
		}
		t := at(*s)
		return &t
	}
	known := func(s string) *envelope.Time {
		if s == "" || s == stateUnknown {
			return nil
		}
		return orNull(&s)
	}
	out := &envelope.Report{Since: at(r.Since), Until: at(r.Until), Every: r.Every, TimeZone: r.TimeZone,
		Host:     envelope.ReportHost{ID: r.Host.ID, Name: r.Host.Name, System: r.Host.System, User: r.Host.User, Nestbox: r.Host.Nestbox, ClaudeCode: r.Host.ClaudeCode},
		Accounts: envelope.Accounts{Part: partOf(r.Logins)}, Usage: envelope.Usage{Part: partOf(r.Usage)}, Tokens: envelope.Tokens{Part: partOf(r.Tokens)},
		Days: envelope.FolderDays{Part: partOf(r.FolderDays)}}
	if l := r.Host.Login; l != nil {
		out.Host.Login = &envelope.Login{Login: coredecl.SharedLogin, Account: l.ID, State: l.State,
			Expires: envelope.Expires{Earlier: known(l.Expires.Earlier), Later: known(l.Expires.Later)}}
	}
	for _, a := range r.Logins.Rows {
		out.Accounts.Rows = append(out.Accounts.Rows, envelope.Account{Account: a.Login, Email: a.Email, Organization: a.Organization, Plan: a.Plan})
	}
	for _, u := range r.Usage.Rows {
		if u.Login == nil {
			continue // nobody's: a receiver has no key to put it under
		}
		row := envelope.Reading{Account: *u.Login, ReadAt: at(u.ReadAt), Login: coredecl.SharedLogin, Plan: u.Plan, State: stateOf(u.State), Reason: u.Reason}
		for _, q := range u.Quotas {
			row.Quotas = append(row.Quotas, envelope.Quota{Kind: q.Kind, Scope: q.Scope, Percent: q.Percent, ResetsAt: orNull(q.ResetsAt), Severity: q.Severity})
		}
		out.Usage.Rows = append(out.Usage.Rows, row)
	}
	if n := len(r.Usage.Rows); n > 0 && len(out.Usage.Rows) == 0 { // none does not mean that nothing was used
		out.Usage.Part = envelope.Part{State: stateUnknown, Reason: r.Usage.Rows[n-1].Reason}
		if out.Usage.Reason == nil {
			none := "no_account"
			out.Usage.Reason = &none
		}
	}
	for _, t := range r.Tokens.Rows {
		out.Tokens.Rows = append(out.Tokens.Rows, envelope.Hour{Hour: at(t.Hour), Account: t.Login, Model: t.Model, Calls: t.Calls, Input: t.Input, Output: t.Output,
			CacheWrite5m: t.CacheWrite5m, CacheWrite1h: t.CacheWrite1h, CacheRead: t.CacheRead, CostUSD: t.CostUSD})
	}
	for _, d := range r.FolderDays.Rows {
		out.Days.Rows = append(out.Days.Rows, envelope.FolderDay{Folder: d.Folder, Day: d.Day, Restarts: int64(d.Restarts), UnplannedRestarts: int64(d.UnplannedRestarts),
			OfflineSeconds: d.OfflineSeconds, UnobservedSeconds: d.UnobservedSeconds, Versions: d.Versions})
	}
	return out, bad
}

func partOf[T any](p reportdoc.Part[T]) envelope.Part {
	return envelope.Part{State: stateOf(p.State), Reason: p.Reason}
}

func stateOf(s string) string {
	if s == reportdoc.Unavailable {
		return stateUnknown
	}
	return s
}

// Shown is the report as nestbox report --json gives it.
type Shown struct {
	Schema int `json:"schema" doc:"the version of this form, the number of the contract with extensions"`
	envelope.Report
}
