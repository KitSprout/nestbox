package reports

import (
	"testing"

	"nestbox/internal/core/reportdoc"
)

// Where nobody is logged in every reading fails and is of no account: that does not pass
// for nothing used.
func TestReadingsOfNoAccountAloneMakeTheUsageUnknown(t *testing.T) {
	const from, until = "2026-12-31T08:00:00Z", "2026-12-31T09:00:00Z"
	account, first, last := "1f2e3d4c", "timeout", "login_invalid"
	nobody := func(reason *string) reportdoc.Usage {
		return reportdoc.Usage{ReadAt: from, State: "unavailable", Reason: reason}
	}
	for name, c := range map[string]struct {
		rows   []reportdoc.Usage
		state  string
		reason string
		left   int
	}{
		"none at all":          {nil, "ok", "", 0},
		"nobody's alone":       {[]reportdoc.Usage{nobody(&first), nobody(&last)}, "unknown", "login_invalid", 0},
		"one without a reason": {[]reportdoc.Usage{nobody(nil)}, "unknown", "no_account", 0},
		"one of an account":    {[]reportdoc.Usage{{Login: &account, ReadAt: from, State: "ok"}, nobody(&last)}, "ok", "", 1},
	} {
		out, err := enveloped(reportdoc.Report{Since: from, Until: until, Usage: reportdoc.Given(c.rows)})
		if err != nil {
			t.Fatal(err)
		}
		reason := ""
		if out.Usage.Reason != nil {
			reason = *out.Usage.Reason
		}
		if out.Usage.State != c.state || reason != c.reason || len(out.Usage.Rows) != c.left {
			t.Errorf("%s: %s %q with %d rows", name, out.Usage.State, reason, len(out.Usage.Rows))
		}
	}
}
