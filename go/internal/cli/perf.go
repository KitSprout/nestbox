package cli

import (
	"encoding/json"
	"fmt"
	"strconv"

	"nestbox/internal/api"
	"nestbox/internal/logx"
	"nestbox/internal/textfmt"
)

// runPerf is nestbox diag perf: the timing records of the logs, read directly,
// summarised per kind of request.
func runPerf(r *run, c command, p parsed) int {
	if len(p.args) > 0 {
		return r.usage(&c, "unexpected argument %q", p.args[0])
	}
	var f logFilter
	if v := last(p.flags["since"]); v != "" {
		t, err := since(v, r.env.Clock.Now(), r.zone)
		if err != nil {
			return r.usage(&c, "--since: %v", err)
		}
		f.since = t
	}
	only := last(p.flags["op"])
	var timings logx.Timings
	err := readLogs(r.env.Layout.Logs(), f, func(rec logx.Record, _ []byte) error {
		if only == "" || logx.SpanName(rec) == only {
			timings.Add(rec)
		}
		return nil
	})
	if err != nil {
		r.errf("The logs could not be read: %v.", err)
		return api.ExitError
	}
	rows := timings.Rows()
	if r.json {
		b, _ := json.Marshal(rows)
		return r.printJSON(b)
	}
	if len(rows) == 0 {
		r.say("No timing records in the logs.")
		return api.ExitOK
	}
	table := make([][]string, len(rows))
	for i, x := range rows {
		table[i] = []string{x.Op, strconv.Itoa(x.Count), fmt.Sprintf("%.1f%%", x.FailRate*100), textfmt.Millis(x.P50Ms),
			textfmt.Millis(x.P95Ms), textfmt.Millis(x.P99Ms), textfmt.Millis(x.MaxMs)}
	}
	r.out.Grid([]string{"OPERATION", "COUNT", "FAILED", "P50", "P95", "P99", "MAX"}, table)
	return api.ExitOK
}
