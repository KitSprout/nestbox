// Package logcmd is the commands that read the logs without the warden: nestbox
// logs, diag perf and diag bundle.
package logcmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// opLogs is the warden's operation behind the debug switch of nestbox logs.
const opLogs = "logs_debug"

// logsRows is how many of the newest records nestbox logs shows when neither
// --since nor --limit is given.
//
//nestbox:fixed logs_rows
const logsRows = 100

// logLineMax is the longest log line read; a longer one is cut off.
const logLineMax = 1 << 20

// logName matches the operational logs: warden.jsonl, keeper.jsonl and
// install.jsonl, and the copies a rotation made of them.
var logName = regexp.MustCompile(`^(warden|keeper|install)(-\d{8}T\d{6}\.\d{3}Z(-\d+)?)?\.jsonl$`)

// logFilter is what nestbox logs selects.
type logFilter struct {
	comp, folder, cid string
	level             logx.Level // the lowest level shown; 0 shows all
	since             time.Time  // zero shows all
	noSpans           bool       // timing records are left out
}

func (f logFilter) keep(r logx.Record) bool {
	switch {
	case f.comp != "" && r.Comp != f.comp:
		return false
	case f.folder != "" && r.Folder != f.folder:
		return false
	case f.cid != "" && r.CID != f.cid:
		return false
	case f.level != 0 && r.Level != 0 && r.Level < f.level:
		return false
	case !f.since.IsZero() && r.T.Before(f.since):
		return false
	case f.noSpans && r.Kind == logx.KindSpan:
		return false
	}
	return true
}

// since reads a --since value: a duration back from now, days included, or a time.
func since(text string, now time.Time, zone *time.Location) (time.Time, error) {
	if d, err := settings.ParseDuration(text); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, text, zone); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a duration such as 2h or 7d, or a time such as 2026-12-12 14:00", text)
}

// logSource is one log file read from its start, record by record.
type logSource struct {
	f   *os.File
	sc  *bufio.Scanner
	cur logx.Record
	raw []byte
	err error // why the file was not read to its end
}

// cutShort is the error of a file that was read, but not to its end.
type cutShort struct{ error }

// next reads the next record that passes the filter; false at the end, or
// where the file could not be read further.
func (s *logSource) next(f logFilter) bool {
	for s.sc.Scan() {
		line := s.sc.Bytes()
		r, err := logx.Decode(line)
		if err != nil || r.T.IsZero() || !f.keep(r) {
			continue
		}
		s.cur, s.raw = r, append(s.raw[:0], line...)
		return true
	}
	if err := s.sc.Err(); err != nil {
		s.err = &cutShort{fmt.Errorf("%s: %w", filepath.Base(s.f.Name()), err)}
	}
	return false
}

// logFiles lists the operational log files, oldest name first.
func logFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && logName.MatchString(e.Name()) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// readLogs calls each for every record that passes the filter, in time order
// across every operational log file. Each file is in time order itself, so the
// files are merged as they are read.
func readLogs(dir string, f logFilter, each func(r logx.Record, raw []byte) error) error {
	names, err := logFiles(dir)
	if err != nil {
		return err
	}
	var srcs []*logSource
	defer func() {
		for _, s := range srcs {
			s.f.Close()
		}
	}()
	for _, n := range names {
		fh, err := os.Open(n)
		if err != nil {
			if os.IsNotExist(err) {
				continue // deleted by the sweep meanwhile
			}
			return err
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 0, 64<<10), logLineMax)
		s := &logSource{f: fh, sc: sc}
		srcs = append(srcs, s)
	}
	live := srcs[:0:0]
	for _, s := range srcs {
		if s.next(f) {
			live = append(live, s)
		}
	}
	for len(live) > 0 {
		best := 0
		for i, s := range live {
			if s.cur.T.Before(live[best].cur.T) {
				best = i
			}
		}
		s := live[best]
		if err := each(s.cur, s.raw); err != nil {
			return err
		}
		if !s.next(f) {
			live = append(live[:best], live[best+1:]...)
		}
	}
	// What the other files hold was given; a file that was not read to its
	// end makes the answer incomplete, which is said.
	for _, s := range srcs {
		if s.err != nil {
			return s.err
		}
	}
	return nil
}

// logLine renders a record as one readable line: its time to the
// millisecond, level, component, operation and folder, its message as every
// line of the program writes one, and its values, each whole and quoted when
// it holds a space.
func logLine(r logx.Record, zone *time.Location) string {
	var b strings.Builder
	lvl := strings.ToUpper(r.Level.String())
	if r.Level == 0 {
		lvl = "-"
	}
	fmt.Fprintf(&b, "%s  %-5s  %-10s %s", r.T.In(zone).Format("2006-01-02 15:04:05.000"), lvl, r.Comp, r.Op)
	if r.Folder != "" {
		fmt.Fprintf(&b, " [%s]", r.Folder)
	}
	fmt.Fprintf(&b, "  %s ", textfmt.DiagnosticText(r.Msg))
	add := func(k, v string) {
		if v == "" {
			return
		}
		if strings.ContainsAny(v, " \"=") {
			v = strconv.Quote(v)
		}
		fmt.Fprintf(&b, " %s=%s", k, v)
	}
	add("code", r.Code)
	add("err", r.Err)
	if r.PID != 0 {
		add("pid", fmt.Sprint(r.PID))
	}
	add("session", r.Session)
	if r.Kind == logx.KindSpan || r.Dur != 0 {
		add("dur", textfmt.Millis(float64(r.Dur.Microseconds())/1000))
	}
	for _, a := range r.Attrs {
		// An attribute whose name the record's own fields take is stored
		// as attr_<name>; the line shows it by its own name.
		add(strings.TrimPrefix(a.Key, "attr_"), logx.ValueText(a.Value))
	}
	add("cid", r.CID)
	return strings.TrimRight(b.String(), " ")
}

// Logs is nestbox logs: the log files read directly, without the warden,
// or, with --debug, the switch that turns debug records on for a while.
func Logs(r *console.Run, c console.Command, p console.Parsed) int {
	_, debug := p.Flags["debug"]
	_, forFlag := p.Flags["for"]
	if debug || forFlag {
		return logsDebug(r, c, p)
	}
	f := logFilter{comp: last(p.Flags["comp"]), folder: last(p.Flags["folder"]), cid: last(p.Flags["cid"])}
	if v := last(p.Flags["level"]); v != "" {
		lvl, err := logx.ParseLevel(v)
		if err != nil {
			return r.Usage(&c, "--level: %v (debug, info, warn or error)", err)
		}
		f.level = lvl
	}
	if v := last(p.Flags["since"]); v != "" {
		t, err := since(v, r.Env.Clock.Now(), r.Zone)
		if err != nil {
			return r.Usage(&c, "--since: %v", err)
		}
		f.since = t
	}
	// Timing records are read by diag perf; they are shown only when --comp
	// names their component.
	f.noSpans = f.comp == ""
	rows := logsRows
	if v := last(p.Flags["limit"]); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return r.Usage(&c, "--limit: %q is not a whole number, 0 or more (0 for no cap)", v)
		}
		rows = n
	} else if !f.since.IsZero() {
		rows = 0
	}
	// The newest rows are kept as the records go by.
	type kept struct {
		rec logx.Record
		raw []byte
	}
	var tail []kept
	total := 0
	err := readLogs(r.Env.Layout.Logs(), f, func(rec logx.Record, raw []byte) error {
		total++
		tail = append(tail, kept{rec, append([]byte(nil), raw...)})
		if rows > 0 && len(tail) > rows {
			tail = tail[1:]
		}
		return nil
	})
	var cut *cutShort
	if err != nil && !errors.As(err, &cut) {
		r.Errf("The logs could not be read: %v.", err)
		return api.ExitError
	}
	if total == 0 && !r.JSON && cut == nil {
		r.Out.Notice("No log records.")
	}
	for _, k := range tail {
		if r.JSON {
			fmt.Fprintf(r.Env.Stdout, "%s\n", chosenFields(r, k.raw))
		} else {
			r.Out.Verbatim(logLine(k.rec, r.Zone))
		}
	}
	if len(tail) < total {
		r.Note("... %d more (--limit 0 for all)", total-len(tail))
	}
	if cut != nil { // what was read is shown, and that it is not all
		r.Errf("The logs were not read to their end: %v.", cut)
		return api.ExitError
	}
	return api.ExitOK
}

// chosenFields is a record's line with only the fields --fields names.
func chosenFields(r *console.Run, raw []byte) []byte {
	var m map[string]json.RawMessage
	if len(r.Fields) == 0 || json.Unmarshal(raw, &m) != nil {
		return raw
	}
	b, _ := json.Marshal(r.OnlyFields(m))
	return b
}

func last(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

// logsDebug asks the warden to turn debug records on for a selector for a
// time.
func logsDebug(r *console.Run, c console.Command, p console.Parsed) int {
	sel, dur := last(p.Flags["debug"]), last(p.Flags["for"])
	if sel == "" || dur == "" || len(p.Args) > 0 || len(p.Flags) > 2 {
		return r.Usage(&c, "--debug <selector> and --for <duration> go together and take no other option")
	}
	resp, err := r.Call(opLogs, map[string]string{"selector": sel, "for": dur})
	if err != nil {
		return r.CallFailed(err)
	}
	r.Notices(resp)
	if !resp.OK {
		return r.Refused(resp)
	}
	var d struct {
		Selector string    `json:"selector"`
		Until    time.Time `json:"until"`
	}
	if err := json.Unmarshal(resp.Data, &d); err != nil {
		r.Errf("The reply could not be read: %v.", err)
		return api.ExitError
	}
	line := fmt.Sprintf("Debug logging for %s is on until %s.", d.Selector, textfmt.Time(d.Until, r.Zone))
	if r.JSON {
		return r.EmitResult(line, resp.Data)
	}
	r.Say("%s", line)
	return api.ExitOK
}
