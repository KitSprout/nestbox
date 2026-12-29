package extension

import (
	"encoding/json"
	"os"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// Operation names of the report of the host.
const (
	// OpReport is nestbox report: the report of a period.
	OpReport = "report_show"
	// OpReportSend gives an extension the report of a period, once.
	OpReportSend = "report_send"
	// OpReportTried answers how the last try to give an extension the report
	// ended, once none is under way.
	OpReportTried = "report_tried"
)

// ReportArgs choose the period of a report: it begins at Since, a time as
// textfmt.ReadTime takes it, and a day ago without one.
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

// ReportNote is how far the report is with an extension, as the warden last
// wrote it beside the extension's record.
type ReportNote struct {
	TakenAt *time.Time `json:"taken_at"` // when the last one was taken; nil: none was
	NextAt  *time.Time `json:"next_at"`  // when the next one is due or tried
	Reason  string     `json:"reason"`   // why the last try was not taken; "" when it was
}

// NoteReport writes how far the report is with the extension name.
func NoteReport(lay layout.Layout, name string, n ReportNote) error {
	if manifest.CheckName(name) != nil {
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

// listedReport is nil when the extension asks for no report.
func (x *Installed) listedReport() *LastRun {
	if x.Manifest.Report == nil {
		return nil
	}
	n := x.reportNote()
	return &LastRun{LastAt: n.TakenAt, NextAt: n.NextAt, Reason: n.Reason}
}
