package app

import (
	"fmt"
	"strings"
	"testing"

	"nestbox/internal/coretest"
)

// The tool of a list whose operation cuts its own rows gives as many as the
// command does, and says how many are left.
func TestTheToolsOfTheRecordsAreCutWhereTheCommandsAre(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, offlineModules()...)
	db := openRaw(t, h.Layout.DB())
	at := h.Clock.Now().UnixMilli()
	for _, x := range []struct {
		tool, table, insert string
		args                map[string]any
	}{
		{"blocked_list", "blocked_entries", `(id, at, file) SELECT 'blk-' || n, %d - n, ''`, nil},
		{"usage_history", "usage_reads", `(read_at, trigger_kind, ok, reason) SELECT %d - n, 'record', 0, 'timeout'`, nil},
		{"folders_history", "online_daily", `(folder, day, day_start, day_end) SELECT 'old', date('2026-01-01', '+' || n || ' days'), %d - n, 0`,
			map[string]any{"folder": "old"}},
		{"sessions_history", "sessions_history", `(at, session, folder, state) SELECT %d - n, 'cse_' || n, 'web', 'active'`, nil},
	} {
		for _, n := range []int{49, 50, 51} {
			if _, err := db.Exec(`DELETE FROM ` + x.table); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(fmt.Sprintf(`WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c WHERE n < %d) INSERT INTO %s `+x.insert+` FROM c`,
				n, x.table, at)); err != nil {
				t.Fatal(err)
			}
			r := h.Tool("entry", "cse_a", x.tool, x.args)
			if !r.OK {
				t.Fatalf("%s: %+v", x.tool, r.Error)
			}
			var text string
			h.Decode(r, &text)
			table, _, _ := strings.Cut(text, "\n\n")
			rows := strings.Count(table, "\n")
			more := strings.Contains(text, "... 1 more (limit takes up to 500)")
			if more {
				rows--
			}
			if !strings.HasSuffix(table, "\n") {
				rows++
			}
			if rows--; rows != min(n, 50) || more != (n > 50) {
				t.Errorf("%s of %d rows gives %d, more %v:\n%s", x.tool, n, rows, more, text)
			}
		}
	}
}
