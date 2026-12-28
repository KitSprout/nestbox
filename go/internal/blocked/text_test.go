package blocked

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

func TestAnItemReadAtATerminalIsItsListsColumnsAsLabelValueLinesThenItsContent(t *testing.T) {
	var out strings.Builder
	data := coretest.AnswerOf(t, declared(), "blocked read", `{"id":"blk-1","kind":"message","from":"box/web/1","to":"box/docs","time":"2026-12-16T09:00:00Z","reason":"scope","size":10,"content":"hello docs"}`)
	if err := renderRead(data, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
		t.Fatal(err)
	}
	at := textfmt.Time(time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC), time.Local)
	want := "ID:      blk-1\nFrom:    box/web/1\nTo:      box/docs\nTime:    " + at + "\nReason:  scope\nSize:    10 B\n\nhello docs\n"
	if got := out.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestAnItemWhoseContentWasCutSaysItsSizeWasMore(t *testing.T) {
	var out strings.Builder
	data := coretest.AnswerOf(t, declared(), "blocked read", `{"id":"blk-1","from":"a","to":"b","time":"2026-12-16T09:00:00Z","reason":"size","size":3000,"content_truncated":true,"content":"x"}`)
	if err := renderRead(data, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Size:    2.9 KB (only its start is kept)\n") {
		t.Errorf("%q", out.String())
	}
}

func declared() *decl.Decl {
	d := decl.New(Name)
	New().Declare(d)
	return d
}
