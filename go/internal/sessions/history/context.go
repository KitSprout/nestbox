package history

import (
	"math"
	"strconv"
	"time"

	"nestbox/internal/textfmt"
)

// ContextUse is a session's context at its last model reply. The window
// is null with the source "unknown" when the model is not in the table.
type ContextUse struct {
	UsedTokens   int64     `json:"used_tokens" doc:"the tokens in use at the last reply"`
	WindowTokens *int64    `json:"window_tokens" doc:"the size of the window it is compacted at; null when not known"`
	WindowSource string    `json:"window_source" doc:"where that size comes from: env, model_setting, setting, default, raised or unknown"`
	Percent      *float64  `json:"percent" doc:"used_tokens as a percentage of the window; above 100 when more is in use than the window set"`
	ResponseAt   time.Time `json:"response_at" doc:"when the last reply came"`
	// CacheUntil is when the prompt cache runs out, estimated from the
	// local records: the last reply's time and the lifetime in use
	// (CacheTTL, in seconds). Null when the lifetime is unknown or the
	// session is not active.
	CacheUntil *time.Time `json:"cache_until" as:"cache_expires_at" doc:"when the prompt cache runs out, estimated"`
	CacheTTL   *int64     `json:"cache_ttl" as:"cache_ttl_seconds" doc:"the cache's lifetime in seconds"`
	NotRead    []string   `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

// Use is the context use of the tokens at a reply, of a window of a size from a source;
// 0 is a size that is not known.
func Use(tokens int64, at time.Time, window int64, source string) *ContextUse {
	u := &ContextUse{UsedTokens: tokens, WindowSource: source, ResponseAt: at.UTC(), NotRead: []string{}}
	if window <= 0 {
		u.NotRead = append(u.NotRead, "window_tokens", "window_source", "percent")
		return u
	}
	p := math.Round(float64(tokens)*1000/float64(window)) / 10
	u.WindowTokens, u.Percent = &window, &p
	return u
}

// ContextText is the context as the sessions tables write it: the tokens in
// use and, when the window is known, their share of it (102k (51.1%)).
func ContextText(u *ContextUse) string {
	s := textfmt.Count(u.UsedTokens)
	if u.Percent != nil {
		s += " (" + strconv.FormatFloat(*u.Percent, 'f', -1, 64) + "%)"
	}
	return s
}

// WithCache adds the cache's end of an active session for a lifetime ttl; 0 is one that
// is not known.
func (u *ContextUse) WithCache(ttl time.Duration) *ContextUse {
	if ttl <= 0 {
		u.NotRead = append(u.NotRead, "cache_expires_at", "cache_ttl_seconds")
		return u
	}
	until, secs := u.ResponseAt.Add(ttl), int64(ttl/time.Second)
	u.CacheUntil, u.CacheTTL = &until, &secs
	return u
}
