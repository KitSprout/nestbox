package core

import (
	"context"
	"errors"
	"time"

	"nestbox/internal/core/reportdoc"
	"nestbox/internal/ipc"
)

// Count counts the tokens of the hours of a period. It runs in a worker.
type Count func(ctx context.Context) ([]reportdoc.Counted, error)

// ReportPart contributes to the report of the host; ReportParts asks every
// contributor.
func ReportPart(fn reportdoc.Contributor) Part {
	return Part{func(h *handle) { h.w.reportParts = append(h.w.reportParts, fn) }}
}

// ReportAccounts contributes whose logins there are.
func ReportAccounts(fn func() reportdoc.Accounts) Part {
	return Part{func(h *handle) { h.w.reportAccounts = fn }}
}

// AccountsOfReport is whose logins there are.
func AccountsOfReport(c Core) reportdoc.Accounts {
	if h, ok := c.(*handle); ok && h.w.reportAccounts != nil {
		return h.w.reportAccounts()
	}
	return reportdoc.Accounts{Reason: "no_reader"}
}

// TokenCounter contributes the count of the tokens used from an hour up to a
// time. fn runs in the loop and gives the count to run in a worker.
func TokenCounter(fn func(from, to time.Time) Count) Part {
	return Part{func(h *handle) { h.w.tokenCounter = fn }}
}

// ReportParts is what the modules give for the report of period p.
func ReportParts(c Core, p reportdoc.Period) *reportdoc.Parts {
	out := &reportdoc.Parts{}
	if h, ok := c.(*handle); ok {
		for _, fn := range h.w.reportParts {
			fn(p, out)
		}
	}
	return out
}

// ErrNoCounter is the error of a count when no module contributed one.
var ErrNoCounter = errors.New("no module counts the tokens")

// CountTokens is the count of the tokens used from the hour from up to to,
// which may lie within an hour.
func CountTokens(c Core, from, to time.Time) Count {
	if h, ok := c.(*handle); ok && h.w.tokenCounter != nil {
		return h.w.tokenCounter(from, to)
	}
	return func(context.Context) ([]reportdoc.Counted, error) { return nil, ErrNoCounter }
}

// ServiceEnviron is the environment the keeper runs the entry's service in,
// else another folder's: what a program nestbox starts for an extension gets.
// False while none is known.
func ServiceEnviron(c Core) ([]string, bool) {
	f := c.Facts()
	for _, folder := range append([]string{EntryFolder}, f.Folders()...) {
		if spec, ok := f.Spec(ipc.Folder(folder)); ok && len(spec.Env) > 0 {
			return spec.Env, true
		}
	}
	return nil, false
}
