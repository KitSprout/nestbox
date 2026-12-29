package extcmd

import (
	"encoding/json"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extask"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// chosen is what the answers make of an extension's report; nil when it asks for none.
func chosen(a extask.Answers) *manifest.ReportChoice { return a.Report }

// sayReport shows what goes out with a report that a menu can turn on.
func sayReport(r *console.Run, c manifest.ReportChoice) {
	r.Prose().Line(2, 4, extension.ReportText(c))
}

// finish ends a command that changed an extension with how its change stands.
// With first, "first report" or "report", it then waits for how the try that
// follows the change ends; an interrupt ends the waiting alone.
func finish(r *console.Run, name, first string, s standing) int {
	said := s.said
	if first != "" {
		if !r.JSON {
			r.Say("%s", said)
			if r.ErrOut.Styled() {
				r.Note("Giving %s its %s... (Ctrl+C ends the waiting only)", name, first)
			}
			said = ""
		}
		said = strings.TrimSpace(said + " " + tried(r, name, first, s.left))
	}
	if r.JSON && s.reply != nil {
		return r.Changed(said, s.reply)
	}
	return r.Result("%s", said)
}

func tried(r *console.Run, name, first string, left bool) string {
	type answer struct {
		t extension.ReportTried
		e *api.Error
	}
	got := make(chan answer, 1)
	r.Hear()
	go func() {
		var a answer
		a.e = ask(r, extension.OpReportTried, extension.ReportTriedArgs{Extension: name}, &a.t)
		got <- a
	}()
	const notWaited = "Not waited for; 'nestbox extensions' shows whether its report was taken."
	if left {
		return notWaited
	}
	select {
	case <-r.Sig:
		return notWaited
	case a := <-got:
		switch {
		case a.e != nil:
			return "nestbox does not answer now; its " + first + " goes out once nestbox runs."
		case a.t.Taken:
			return "Its " + first + " was taken."
		case a.t.Reason == "":
			return "Its " + first + " goes out once nestbox has read your login shell's environment."
		}
		how := "Its " + first + " was not taken: " + a.t.Reason
		if a.t.NextAt != nil {
			how += "; nestbox tries again at " + textfmt.Time(*a.t.NextAt, r.Zone)
		}
		return how + "."
	}
}

func last(p console.Parsed, name string) string {
	if v := p.Flags[name]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

func waiting(r *console.Run, c console.Command) {
	if c.Waiting != "" && r.ErrOut.Styled() {
		r.Note("%s", c.Waiting)
	}
}

// Report shows the report of this host and, for a person, which extensions
// get it.
func Report(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unknown command %q", c.Name+" "+p.Args[0])
	}
	waiting(r, c)
	var data json.RawMessage
	if e := ask(r, extension.OpReport, extension.ReportArgs{Since: last(p, "since")}, &data); e != nil {
		return r.PrintError(e)
	}
	if r.JSON {
		return r.Answer(c, data)
	}
	rows, e := find(r, "") // before anything is shown
	if e != nil {
		return r.PrintError(e)
	}
	if err := c.Render(data, r.Out); err != nil {
		return failed(r, "The report cannot be shown", err)
	}
	r.Out.Blank()
	any := false
	for _, x := range rows {
		if x.Report == nil || x.Choices.Report == nil || !x.Choices.Report.On {
			continue
		}
		any = true
		every := x.Choices.Report.Every
		live := every == (manifest.ReportChoice{Live: true}).EveryText()
		parts := []string{}
		if t := x.Report.LastAt; t != nil {
			parts = append(parts, "last taken "+textfmt.Time(*t, r.Zone))
		}
		if t := x.Report.NextAt; t != nil {
			parts = append(parts, map[bool]string{false: "next at ", true: "next at the latest "}[live]+textfmt.Time(*t, r.Zone))
		}
		line := x.Name + " gets it every " + every
		if live {
			line = x.Name + " gets it live, with each usage reading"
		}
		if len(parts) > 0 {
			line += ": " + strings.Join(parts, ", ")
		}
		if why := x.Report.Reason; why != "" {
			line += "; the last one was not taken: " + why
		}
		r.Say("%s", line)
	}
	if !any {
		r.Say("No extension gets it.")
	}
	return api.ExitOK
}

// ReportSend gives an extension the report of a period once.
func ReportSend(r *console.Run, c console.Command, p console.Parsed) int {
	if code, ok := r.OneArgument(c, p); !ok {
		return code
	}
	name := p.Args[0]
	waiting(r, c)
	var data json.RawMessage
	if e := ask(r, extension.OpReportSend, extension.ReportSendArgs{Extension: name, Since: last(p, "since")}, &data); e != nil {
		return r.PrintError(e)
	}
	var t extension.ReportTried
	if err := json.Unmarshal(data, &t); err != nil {
		return failed(r, "The answer cannot be read", err)
	}
	if !t.Taken {
		return r.PrintError(&api.Error{Code: "not_taken", Exit: api.ExitError, Message: name + " did not take the report: " + t.Reason})
	}
	if r.JSON {
		return r.PrintJSON(data)
	}
	if err := c.Render(data, r.Out); err != nil {
		return failed(r, "The answer cannot be shown", err)
	}
	return api.ExitOK
}
