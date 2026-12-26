package extension

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// Operation names of the report of the host.
const (
	// OpReport is nestbox report: the report of a period.
	OpReport = "report"
	// OpReportSend gives an extension the report of a period, once.
	OpReportSend = "report_send"
	// OpReportTried answers how the last try to give an extension the report
	// ended, once none is under way.
	OpReportTried = "report_tried"
)

// ReportArgs choose the period of a report: it begins at Since, a time as
// ReadTime takes it, and a day ago without one.
type ReportArgs struct {
	Since string `json:"since,omitempty"`
}

// ReportSendArgs name the extension and the period.
type ReportSendArgs struct {
	Extension string `json:"extension"`
	Since     string `json:"since,omitempty"`
}

// ReportTriedArgs name the extension.
type ReportTriedArgs struct {
	Extension string `json:"extension"`
}

// ReportTried is how a try to give an extension the report ended.
type ReportTried struct {
	Taken  bool       `json:"taken" doc:"whether the extension took it"`
	Reason string     `json:"reason" doc:"why it did not, empty when it did"`
	NextAt *time.Time `json:"next_at" doc:"when nestbox tries again or gives the next one"`
}

const (
	// ReportFloor is the shortest interval at which an extension is given
	// the report of the host.
	ReportFloor = 5 * time.Minute
	// ReportFirstSpan is how long before it is turned on the report begins,
	// so that a receiver starts with a whole week of the quotas.
	ReportFirstSpan = 7 * 24 * time.Hour
	// LiveAtLeast is how long a live report waits at most for a reading of
	// the usage: there may be none, and the tokens go on.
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
		p.bad("%s", notKnown(fmt.Sprintf("the field %q of %s", k, at)))
	}
	r := &Reporting{}
	r.Run, r.Timeout = p.program(f, at)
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

// Reporters are the installed extensions whose report is turned on, with
// what was chosen, read from their records alone; unread are those whose
// record cannot be read.
func Reporters(lay layout.Layout) (on map[string]ReportChoice, unread []string) {
	on = map[string]ReportChoice{}
	entries, err := os.ReadDir(lay.Extensions())
	if err != nil {
		return on, nil
	}
	for _, e := range entries {
		name := e.Name()
		if CheckName(name) != nil {
			continue
		}
		b, ok, err := fsx.ReadIfExists(lay.ExtensionRecord(name))
		if err == nil && !ok {
			continue // removed, its data kept
		}
		var r Record
		if err != nil || json.Unmarshal(b, &r) != nil {
			unread = append(unread, name)
		} else if r.Report != nil && r.Report.On {
			on[name] = *r.Report
		}
	}
	return on, unread
}

// ReportNote is how far the report is with an extension, as the warden last
// wrote it beside the extension's record.
type ReportNote struct {
	TakenAt *time.Time `json:"taken_at"` // when the last one was taken; nil: none was
	NextAt  *time.Time `json:"next_at"`  // when the next one is due or tried
	Reason  string     `json:"reason"`   // why the last try was not taken; "" when it was
}

// NoteReport writes how far the report is with the extension name.
func NoteReport(lay layout.Layout, name string, n ReportNote) error {
	if CheckName(name) != nil {
		return nil
	}
	if _, err := os.Stat(lay.ExtensionRecord(name)); err != nil {
		return nil // removed meanwhile
	}
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return fsx.WriteFile(lay.ExtensionReport(name), append(b, '\n'), layout.FileMode)
}

// reportNote is what NoteReport kept, nothing while the report is off.
func (x *Installed) reportNote() ReportNote {
	var n ReportNote
	if x.Record.Report == nil || !x.Record.Report.On {
		return n
	}
	b, ok, err := fsx.ReadIfExists(x.lay.ExtensionReport(x.Name))
	if !ok || err != nil || json.Unmarshal(b, &n) != nil {
		return ReportNote{}
	}
	return n
}

// NotTaken says why the last report was not taken; "" when it was.
func (x *Installed) NotTaken() string {
	n := x.reportNote()
	if n.Reason == "" {
		return ""
	}
	why := "its report was not taken: " + n.Reason
	if n.NextAt != nil {
		why += "; tried again at " + textfmt.Time(*n.NextAt, nil)
	}
	return why
}

// ListedReport is the report of an extension that asks for it, in nestbox
// extensions --json.
type ListedReport struct {
	On      bool       `json:"on" doc:"whether it is turned on"`
	Every   string     `json:"every" doc:"live, with each reading of the usage, or the interval it is given at, such as 1h"`
	TakenAt *time.Time `json:"taken_at" doc:"when the last one was taken"`
	NextAt  *time.Time `json:"next_at" doc:"when the next one is due, or tried again"`
	Reason  string     `json:"reason" doc:"why the last one was not taken; null when it was" is:"text or null"`
}

// listedReport is nil when the extension asks for no report.
func (x *Installed) listedReport() *ListedReport {
	if x.Manifest.Report == nil {
		return nil
	}
	l := &ListedReport{Every: x.Manifest.Report.Proposed().EveryText()}
	if c := x.Record.Report; c != nil {
		n := x.reportNote()
		l.On, l.Every, l.TakenAt, l.NextAt, l.Reason = c.On, c.EveryText(), n.TakenAt, n.NextAt, n.Reason
	}
	return l
}
