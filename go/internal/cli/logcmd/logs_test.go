package logcmd

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"nestbox/internal/logx"
)

func TestALogLineShowsALargeNumberInFull(t *testing.T) {
	r, err := logx.Decode(logx.Encode(logx.Record{Level: logx.Info, Comp: "resources", Op: "resources.sweep",
		Msg: "the sweep ran", Attrs: []slog.Attr{slog.Int64("warden_rss_bytes", 24739840), slog.Float64("share", 0.25)}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{" warden_rss_bytes=24739840", " share=0.25"} {
		if l := logLine(r, time.UTC); !strings.Contains(l, want) {
			t.Errorf("%q, want %q in it", l, want)
		}
	}
}

func TestATimingRecordsLineShowsItsTimeInMilliseconds(t *testing.T) {
	for d, want := range map[time.Duration]string{412 * time.Microsecond: " dur=0.41ms", 12 * time.Millisecond: " dur=12ms"} {
		if l := logLine(logx.Record{Level: logx.Info, Comp: "core", Op: "core.request", Kind: logx.KindSpan, Dur: d}, time.UTC); !strings.Contains(l, want) {
			t.Errorf("%v: %q, want %q in it", d, l, want)
		}
	}
}

// A log line is read whole: a long hash is not cut, a value with a space is
// quoted so it reads on its own, and the message is written as every other
// line of the program, in lower case without a final period.
func TestALogLineKeepsEveryValueWholeAndReadable(t *testing.T) {
	hash := strings.Repeat("30c0c5246", 8)[:64]
	r := logx.Record{T: time.Date(2026, 12, 16, 11, 22, 56, 0, time.UTC), Level: logx.Info, Comp: "keeper",
		Op: "service.start", Folder: "docs", Msg: "The service started.", PID: 2884,
		Attrs: []slog.Attr{slog.String("spec_id", hash), slog.String("by", "terminal (pid 7)")}}
	want := "2026-12-16 11:22:56.000  INFO   keeper     service.start [docs]  the service started  pid=2884 spec_id=" + hash +
		` by="terminal (pid 7)"`
	if line := logLine(r, time.UTC); line != want {
		t.Errorf("line\n%q\nwant\n%q", line, want)
	}
}
