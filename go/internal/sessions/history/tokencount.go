package sessions

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/logx"
	"nestbox/internal/sessions/tokens"
	"nestbox/internal/store"
)

// readAgainMax is the longest period whose transcripts are remembered, so that
// the next count reads only what is new: live reports are of the last hour or
// two.
const readAgainMax = 6 * time.Hour

// errNoCalls says sessions had turns and no transcript holds a call of them:
// Claude Code writes them in another way than this program knows, or
// elsewhere, and a count of nothing would look like nothing used.
var errNoCalls = errors.New("sessions had turns, and no transcript holds a call")

// countTokens is the count of the tokens used from the hour from up to to, in the transcripts of the config folder the services use,
// with their cost at the prices Claude Code keeps now.
func (m *Module) countTokens(from, to time.Time) core.Count {
	projects := filepath.Join(m.c.Layout().ConfigDir, "projects")
	judged := to
	if !to.Equal(to.Truncate(time.Hour)) {
		// Of an hour under way, or only just over, a turn can be known before
		// its call is written.
		judged = to.Add(-10 * time.Minute).Truncate(time.Hour)
	}
	turns := m.hadTurns(from, judged)
	reader := &m.tokens
	if to.Sub(from) > readAgainMax {
		reader = new(tokens.Reader) // a long period once: nothing of it is kept in memory
	}
	return func(ctx context.Context) ([]reportdoc.Counted, error) {
		prices, err := tokens.ReadPrices(m.c.Layout().GlobalConfig())
		if err != nil {
			m.c.Log().Info("sessions.prices", "the prices could not be read; the tokens are given without their cost", "error", err.Error())
		}
		rows, own, err := reader.Count(ctx, projects, from, to, prices)
		switch {
		case errors.Is(err, tokens.ErrForm):
			return nil, logx.Code(err, "form_unknown")
		case err != nil:
			return nil, logx.Code(err, "read_failed")
		case len(rows) == 0 && turns && !own:
			return nil, logx.Code(errNoCalls, "no_calls")
		}
		out := make([]reportdoc.Counted, 0, len(rows))
		for _, r := range rows {
			out = append(out, reportdoc.Counted{Organization: r.Organization, Tokens: reportdoc.Tokens{
				Hour: r.Hour.Format(time.RFC3339), Model: r.Model, Calls: r.Calls, Input: r.Input, Output: r.Output,
				CacheWrite5m: r.CacheWrite5m, CacheWrite1h: r.CacheWrite1h, CacheRead: r.CacheRead, CostUSD: r.CostUSD}})
		}
		return out, nil
	}
}

// hadTurns says whether a session is known to have had a turn from from up
// to to, by the sessions history: a row with more turns than the session's
// row before it. A row tells of the time since the look before, so those of
// the first interval may tell of a turn before from and do not count. After a
// sleep the first look tells of the time before it: the count then fails until
// the next call, and a later report has the hour. (The history's time of the
// last answer does not help: it is read from the transcripts too.)
func (m *Module) hadTurns(from, to time.Time) bool {
	var one int
	err := m.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM sessions_history h WHERE h.at >= ? AND h.at < ? AND h.turns >
			COALESCE((SELECT p.turns FROM sessions_history p WHERE p.session = h.session AND p.id < h.id ORDER BY p.id DESC LIMIT 1), 0))`,
			from.Add(m.historyInterval()).UnixMilli(), to.UnixMilli()).Scan(&one)
	})
	return err == nil && one == 1
}
