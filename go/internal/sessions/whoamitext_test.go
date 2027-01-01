package sessions

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/textfmt"
)

// What a session is told of itself: what there is none of is -, what could not be read
// is unknown.
func TestTheTextOfWhoamiTellsNoneFromNotRead(t *testing.T) {
	t.Parallel()
	text := func(r Identity) string {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := renderWhoami(b, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	at, percent, model, address, id, folder := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), float64(51), "claude-opus-4-6", "box/web/1", "cse_a", "web"
	r := Identity{Host: "box", ID: &id, Folder: &folder, Address: &address, Model: &model, StartedAt: &at,
		Context: &IdentityContext{UsedTokens: 102000, Percent: &percent}, Now: "2026-12-01T10:00:00+08:00", TimeZone: "Asia/Taipei"}
	want := "Address:     box/web/1\nID:          cse_a\nTitle:       -\nHost:        box\nFolder:      web\nModel:       claude-opus-4-6\n" +
		"Started:     2026-12-01 09:00\nContext:     102k (51%)\nTranscript:  -\nHost time:   Tuesday 2026-12-01 10:00:00 +08:00 Asia/Taipei\n"
	if got := text(r); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	r.Model, r.Context, r.NotRead = nil, nil, []string{"model", "context"}
	if got := text(r); !strings.Contains(got, "Model:       unknown\n") || !strings.Contains(got, "Context:     unknown\n") {
		t.Errorf("not read:\n%s", got)
	}
	r.NotRead = nil
	if got := text(r); !strings.Contains(got, "Model:       -\n") || !strings.Contains(got, "Context:     -\n") {
		t.Errorf("before a reply:\n%s", got)
	}
}
