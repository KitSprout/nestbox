package cli

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/logx"
)

// PerfRow is the timings of one operation: how often it ran, how often it
// failed, and its slowest-but-few durations in milliseconds.
type PerfRow struct {
	Op       string  `json:"op"`
	Count    int     `json:"count"`
	Failures int     `json:"failures"`
	FailRate float64 `json:"fail_rate"`
	P50Ms    int64   `json:"p50_ms"`
	P95Ms    int64   `json:"p95_ms"`
	P99Ms    int64   `json:"p99_ms"`
	MaxMs    int64   `json:"max_ms"`
}

// Perf summarises timing records (those of kind span) per operation, ordered
// by operation name. A record failed when its ok attribute is false or it
// carries a reason code.
func Perf(recs []logx.Record) []PerfRow {
	byOp := map[string][]time.Duration{}
	failed := map[string]int{}
	for _, r := range recs {
		if r.Kind != logx.KindSpan {
			continue
		}
		byOp[r.Op] = append(byOp[r.Op], r.Dur)
		if r.Attr("ok") == "false" || r.Code != "" {
			failed[r.Op]++
		}
	}
	rows := make([]PerfRow, 0, len(byOp))
	for op, d := range byOp {
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		rows = append(rows, PerfRow{Op: op, Count: len(d), Failures: failed[op],
			FailRate: float64(failed[op]) / float64(len(d)),
			P50Ms:    percentile(d, 50).Milliseconds(), P95Ms: percentile(d, 95).Milliseconds(),
			P99Ms: percentile(d, 99).Milliseconds(), MaxMs: d[len(d)-1].Milliseconds()})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Op < rows[j].Op })
	return rows
}

// percentile is the nearest-rank percentile of d, which is sorted.
func percentile(d []time.Duration, p float64) time.Duration {
	rank := int(math.Ceil(p / 100 * float64(len(d))))
	if rank < 1 {
		rank = 1
	}
	return d[rank-1]
}

// runPerf is nestbox diag perf: the timing records of the logs, read directly,
// summarised per operation.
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
	var recs []logx.Record
	err := readLogs(r.env.Layout.Logs(), f, func(rec logx.Record, _ []byte) error {
		if rec.Kind == logx.KindSpan && (only == "" || rec.Op == only) {
			recs = append(recs, rec)
		}
		return nil
	})
	if err != nil {
		r.errf("The logs could not be read: %v.", err)
		return api.ExitError
	}
	rows := Perf(recs)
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
		table[i] = []string{x.Op, strconv.Itoa(x.Count), fmt.Sprintf("%.1f%%", x.FailRate*100), fmt.Sprintf("%dms", x.P50Ms),
			fmt.Sprintf("%dms", x.P95Ms), fmt.Sprintf("%dms", x.P99Ms), fmt.Sprintf("%dms", x.MaxMs)}
	}
	r.out.Grid([]string{"OPERATION", "COUNT", "FAILED", "P50", "P95", "P99", "MAX"}, table)
	return api.ExitOK
}
