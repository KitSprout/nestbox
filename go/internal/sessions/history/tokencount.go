package history

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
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

// CountTokens is the count of the tokens used from the hour from up to to, in the transcripts of the config folder the services use,
// with their cost at the prices Claude Code keeps now. An hour with an answer that does not read is left out once it has been over for a
// week: an update that reads it is no longer waited for.
func (h *History) CountTokens(from, to time.Time) reportdoc.Count {
	projects := filepath.Join(h.c.Layout().ConfigDir, "projects")
	judged := to
	if !to.Equal(to.Truncate(time.Hour)) {
		// Of an hour under way, or only just over, a turn can be known before
		// its call is written.
		judged = to.Add(-10 * time.Minute).Truncate(time.Hour)
	}
	h.lookForPrices()
	turns := h.hadTurns(from, judged)
	period := tokens.Period{From: from, To: to, GiveUp: clock.Calendar(h.c.Now()).Add(-manifest.ReportFirstSpan)}
	reader := &h.tokens
	if to.Sub(from) > readAgainMax {
		reader = new(tokens.Reader) // a long period once: nothing of it is kept in memory
	}
	return func(ctx context.Context) ([]reportdoc.Counted, error) {
		prices, err := tokens.ReadPrices(h.c.Layout().GlobalConfig())
		if err != nil {
			h.c.Log().Info("sessions.prices", "the prices could not be read; the tokens are given without their cost", "error", err.Error())
		}
		counted, err := reader.Count(ctx, projects, period, prices)
		rows := counted.Rows
		h.sayLeftOut(counted.Left)
		switch {
		case errors.Is(err, tokens.ErrForm):
			return nil, logx.Code(err, "form_unknown")
		case err != nil:
			return nil, logx.Code(err, "read_failed")
		case len(rows) == 0 && turns && !counted.Own && len(counted.Left) == 0:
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

// sayLeftOut has the log name each hour that was given up, once.
func (h *History) sayLeftOut(hours map[time.Time]error) {
	for _, hour := range slices.SortedFunc(maps.Keys(hours), time.Time.Compare) {
		if _, said := h.leftOut.LoadOrStore(hour, true); !said {
			h.c.Log().WarnErr("sessions.tokens", logx.Code(hours[hour], "form_unknown"), "an hour of tokens is left out: an answer in it could not be read for a week", "hour", hour.Format(time.RFC3339))
		}
	}
}

// lookForPrices tells whether the version in use keeps its prices in the form known. It
// looks at each count: what an earlier version wrote stays in the file for a while.
func (h *History) lookForPrices() {
	const prices = "model_prices"
	version := h.c.Facts().ClaudeInUse()
	if version == "" {
		return
	}
	core.Go(h.c, "sessions.prices", 0, h.c.Layout().GlobalConfig(), func(_ context.Context, path string) (claudetext.Has, error) {
		b, err := os.ReadFile(path)
		return claudetext.HasPrices(b), err
	}, func(has claudetext.Has, err error) {
		if err == nil && has != claudetext.HasUntold {
			core.SeeCapability(h.c, core.CapabilitySeen{Version: version, Capability: prices, There: has == claudetext.HasIt})
		}
	})
}

// hadTurns says whether a session is known to have had a turn from from up
// to to, by the sessions history: a row with more turns than the session's
// row before it. A row tells of the time since the look before, so those of
// the first interval may tell of a turn before from and do not count. After a
// sleep the first look tells of the time before it: the count then fails until
// the next call, and a later report has the hour. (The history's time of the
// last answer does not help: it is read from the transcripts too.)
func (h *History) hadTurns(from, to time.Time) bool {
	var one int
	err := h.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM sessions_history h WHERE h.at >= ? AND h.at < ? AND h.turns >
			COALESCE((SELECT p.turns FROM sessions_history p WHERE p.session = h.session AND p.id < h.id ORDER BY p.id DESC LIMIT 1), 0))`,
			from.Add(h.interval()).UnixMilli(), to.UnixMilli()).Scan(&one)
	})
	return err == nil && one == 1
}
