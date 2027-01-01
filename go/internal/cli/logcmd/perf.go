package logcmd

import (
	"encoding/json"
	"fmt"
	"strconv"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/logx"
	"nestbox/internal/textfmt"
)

// Perf is nestbox diag perf: the timing records of the logs, read directly,
// summarised per kind of request.
func Perf(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	var f logFilter
	if v := last(p.Flags["since"]); v != "" {
		t, err := textfmt.ReadTime(v, r.Env.Clock.Now(), r.Zone)
		if err != nil {
			return r.Usage(&c, "--since: %v", err)
		}
		f.since = t
	}
	only := last(p.Flags["op"])
	var timings logx.Timings
	err := readLogs(r.Env.Layout.Logs(), f, func(rec logx.Record, _ []byte) error {
		if only == "" || logx.SpanName(rec) == only {
			timings.Add(rec)
		}
		return nil
	})
	if err != nil {
		r.Errf("The logs could not be read: %v.", err)
		return api.ExitError
	}
	rows := timings.Rows()
	if r.JSON {
		// --fields chooses in each row.
		b, _ := json.Marshal(rows)
		all := []map[string]any{}
		_ = json.Unmarshal(b, &all)
		if len(r.Fields) > 0 {
			kept := make([]map[string]any, len(all))
			for i, row := range all {
				kept[i] = map[string]any{}
				for _, f := range r.Fields {
					if v, ok := row[f]; ok {
						kept[i][f] = v
					}
				}
			}
			all = kept
		}
		return r.EmitOwn(map[string]any{"not_read": []string{}, "rows": all})
	}
	if len(rows) == 0 {
		r.Say("No timing records in the logs.")
		return api.ExitOK
	}
	table := make([][]string, len(rows))
	for i, x := range rows {
		table[i] = []string{x.Op, strconv.Itoa(x.Count), fmt.Sprintf("%.1f%%", x.FailRate*100), textfmt.Millis(x.P50Ms),
			textfmt.Millis(x.P95Ms), textfmt.Millis(x.P99Ms), textfmt.Millis(x.MaxMs)}
	}
	r.Out.Grid([]string{"OPERATION", "COUNT", "FAILED", "P50", "P95", "P99", "MAX"}, table)
	return api.ExitOK
}
