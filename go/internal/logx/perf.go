package logx

import (
	"math"
	"slices"
	"sort"
	"time"
)

// PerfRow is the timings of one kind of operation: how often it ran, how often
// it failed, and its p50, p95, p99 and longest durations in milliseconds, to
// the microsecond.
type PerfRow struct {
	Op       string  `json:"op"`
	Count    int     `json:"count"`
	Failures int     `json:"failures"`
	FailRate float64 `json:"fail_rate"`
	P50Ms    float64 `json:"p50_ms"`
	P95Ms    float64 `json:"p95_ms"`
	P99Ms    float64 `json:"p99_ms"`
	MaxMs    float64 `json:"max_ms"`
}

// SpanName is what a timing record times: the kind of request (its own op
// attribute, stored as attr_op) where it has one, else the record's
// operation.
func SpanName(r Record) string {
	if op := r.Attr("attr_op"); op != "" {
		return op
	}
	return r.Op
}

// Timings adds up timing records as they are read, so that reading a long log
// holds a number for each record and not the record. The zero value is ready.
type Timings struct{ of map[string]*timed }

type timed struct {
	took   []time.Duration
	failed int
}

// Add counts r in when it is a timing record (kind span). It failed when its
// ok attribute is false or it carries a reason code.
func (t *Timings) Add(r Record) {
	if r.Kind != KindSpan {
		return
	}
	name := SpanName(r)
	x := t.of[name]
	if x == nil {
		if t.of == nil {
			t.of = map[string]*timed{}
		}
		x = &timed{}
		t.of[name] = x
	}
	x.took = append(x.took, r.Dur)
	if r.Attr("ok") == "false" || r.Code != "" {
		x.failed++
	}
}

// Rows are the timings of each kind, the slowest (by p95) first.
func (t *Timings) Rows() []PerfRow {
	rows := make([]PerfRow, 0, len(t.of))
	for name, x := range t.of {
		slices.Sort(x.took)
		rows = append(rows, PerfRow{Op: name, Count: len(x.took), Failures: x.failed,
			FailRate: float64(x.failed) / float64(len(x.took)),
			P50Ms:    millis(percentile(x.took, 50)), P95Ms: millis(percentile(x.took, 95)),
			P99Ms: millis(percentile(x.took, 99)), MaxMs: millis(x.took[len(x.took)-1])})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].P95Ms != rows[j].P95Ms {
			return rows[i].P95Ms > rows[j].P95Ms
		}
		return rows[i].Op < rows[j].Op
	})
	return rows
}

func millis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// percentile is the nearest-rank percentile of d, which is sorted.
func percentile(d []time.Duration, p float64) time.Duration {
	rank := int(math.Ceil(p / 100 * float64(len(d))))
	if rank < 1 {
		rank = 1
	}
	return d[rank-1]
}
