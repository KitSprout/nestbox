package logx

import (
	"math"
	"sort"
	"time"
)

// PerfRow is the timings of one operation: how often it ran, how often it
// failed, and its p50, p95, p99 and longest durations in milliseconds.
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
func Perf(recs []Record) []PerfRow {
	byOp := map[string][]time.Duration{}
	failed := map[string]int{}
	for _, r := range recs {
		if r.Kind != KindSpan {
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
