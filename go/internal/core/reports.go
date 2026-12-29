package core

import (
	"context"
	"time"

	"nestbox/internal/core/reportdoc"
)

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
func TokenCounter(fn func(from, to time.Time) reportdoc.Count) Part {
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

// CountTokens is the count of the tokens used from the hour from up to to,
// which may lie within an hour.
func CountTokens(c Core, from, to time.Time) reportdoc.Count {
	if h, ok := c.(*handle); ok && h.w.tokenCounter != nil {
		return h.w.tokenCounter(from, to)
	}
	return func(context.Context) ([]reportdoc.Counted, error) { return nil, reportdoc.ErrNoCounter }
}
