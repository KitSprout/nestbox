package logx

import (
	"log/slog"
	"testing"
	"time"
)

func timing(op string, d time.Duration, attrs ...slog.Attr) Record {
	return Record{Op: op, Kind: KindSpan, Dur: d, Attrs: attrs}
}

func TestTimingsAreAddedUpPerKindOfRequestAndTheSlowestComesFirst(t *testing.T) {
	var ts Timings
	for i := 1; i <= 100; i++ {
		ts.Add(timing("core.request", time.Duration(i)*time.Microsecond, slog.String("attr_op", "status"), slog.Bool("ok", i > 10)))
	}
	ts.Add(timing("core.request", 1200*time.Millisecond, slog.String("attr_op", "usage"), slog.Bool("ok", true)))
	ts.Add(timing("rollout.switch", 4*time.Second))    // one that names no kind of its own
	ts.Add(Record{Op: "core.request", Dur: time.Hour}) // no timing record
	rows := ts.Rows()
	if len(rows) != 3 || rows[0].Op != "rollout.switch" || rows[1].Op != "usage" || rows[2].Op != "status" {
		t.Fatalf("rows %+v", rows)
	}
	want := PerfRow{Op: "status", Count: 100, Failures: 10, FailRate: 0.1, P50Ms: 0.05, P95Ms: 0.095, P99Ms: 0.099, MaxMs: 0.1}
	if rows[2] != want {
		t.Errorf("%+v, want %+v", rows[2], want)
	}
}

func TestATimingRecordKeepsItsMicrosecondsAndOneWithoutThemIsReadByItsMilliseconds(t *testing.T) {
	r, err := Decode(Encode(timing("core.request", 412*time.Microsecond)))
	if err != nil || r.Dur != 412*time.Microsecond {
		t.Fatalf("%v, %v", r.Dur, err)
	}
	r, err = Decode([]byte(`{"v":1,"op":"core.request","dur_ms":7,"kind":"span"}`))
	if err != nil || r.Dur != 7*time.Millisecond {
		t.Fatalf("%v, %v", r.Dur, err)
	}
}

func TestPercentileIsTheNearestRank(t *testing.T) {
	d := []time.Duration{1, 2, 3, 4}
	if percentile(d, 50) != 2 || percentile(d, 95) != 4 || percentile(d, 25) != 1 || percentile(d[:1], 99) != 1 {
		t.Error("percentile")
	}
}
