package manifest

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

const (
	// ReportFloor is the shortest interval at which an extension is given
	// the report of the host, and the shortest time between two tries of
	// one.
	//
	//nestbox:fixed report_interval_floor
	ReportFloor = 5 * time.Minute
	// ReportFirstSpan is how long before it is turned on the report begins,
	// so that a receiver starts with a whole week of the quotas.
	//
	//nestbox:fixed report_first_span
	ReportFirstSpan = 7 * 24 * time.Hour
	// LiveAtLeast is how long a live report waits at most for a reading of
	// the usage: there may be none, and the tokens go on.
	//
	//nestbox:fixed report_live_at_least
	LiveAtLeast = time.Hour
	// live is the word for a report with each reading, in a manifest and in
	// JSON.
	live = "live"
)

// ParseInterval reads the interval of a report as a manifest and a person
// write it: 5m, 1h, 1d.
func ParseInterval(text string) (time.Duration, error) {
	d, err := settings.ParseDuration(strings.TrimSpace(text))
	switch {
	case err != nil:
		return 0, fmt.Errorf("%q is not a duration, such as 1h or 1d", text)
	case d < ReportFloor:
		return 0, fmt.Errorf("the shortest interval is %s", textfmt.Span(ReportFloor))
	}
	return d, nil
}

// Reporting is what a manifest says of the report of the host: nestbox runs
// Run with it on standard input, again and again.
type Reporting struct {
	Live    bool          `json:"live"`  // proposed with each reading of the usage
	Every   time.Duration `json:"every"` // the interval proposed to the user
	Run     []string      `json:"run"`
	Timeout time.Duration `json:"timeout,omitempty"` // 0: ItemTimeout
}

// Limit is how long the run for one report may take.
func (r Reporting) Limit() time.Duration { return itemLimit(r.Timeout) }

// report reads the manifest's report.
func (p *parser) report(raw json.RawMessage) *Reporting {
	const at = "report"
	f, unknown := p.object(raw, at, "every", "run", "timeout")
	if f == nil {
		return nil
	}
	for _, k := range unknown {
		p.unknown("the field %q of %s", k, at)
	}
	r := &Reporting{}
	r.Run, r.Timeout = p.program(f, at)
	return p.every(r, f, at)
}

// every reads the interval of a report into r.
func (p *parser) every(r *Reporting, f map[string]json.RawMessage, at string) *Reporting {
	if _, ok := f["every"]; !ok {
		p.bad("%s has no every, the interval it is given at, such as 1h", at)
		return r
	}
	n := len(p.problems)
	text := p.text(f["every"], "every of "+at)
	if text == live {
		r.Live, r.Every = true, LiveAtLeast
		return r
	}
	every, err := ParseInterval(text)
	if err != nil && len(p.problems) == n {
		p.bad("every of %s: %v", at, err)
	}
	r.Every = every
	return r
}

// ReportChoice is what the user chose for the report an extension asks for.
type ReportChoice struct {
	On    bool          `json:"on"`
	Live  bool          `json:"live,omitempty"` // with each reading of the usage
	Every time.Duration `json:"every"`          // the interval, kept while it is live or off
	// From is where what the extension is given begins.
	From time.Time `json:"from,omitzero"`
}

// Proposed is the choice of an extension added without changing it.
func (r Reporting) Proposed() ReportChoice {
	return ReportChoice{On: true, Live: r.Live, Every: r.Every}
}

// Interval is how long after the last report the next is due at the latest.
func (c ReportChoice) Interval() time.Duration {
	if c.Live {
		return LiveAtLeast
	}
	return c.Every
}

// EveryText is the interval as JSON gives it: live, or such as 1h.
func (c ReportChoice) EveryText() string {
	if c.Live {
		return live
	}
	return textfmt.Duration(c.Every)
}

// After is the choice as it is kept from now on, old being the one before,
// nil when there was none.
func (c ReportChoice) After(old *ReportChoice, now time.Time) ReportChoice {
	switch {
	case c.On && (old == nil || !old.On):
		c.From = now.UTC().Add(-ReportFirstSpan)
	case old != nil:
		c.From = old.From
	}
	return c
}
