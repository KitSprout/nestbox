package usage

import (
	"time"

	"nestbox/internal/claudecli"
)

// reusable reports whether reading r may answer a direct query at now
// instead of a new read: a successful or rate-limited read under
// reuseWithin old. Other failures are not reused, so the next query tries
// again.
func reusable(r reading, now time.Time) bool {
	return (r.OK || r.Reason == claudecli.ReasonRateLimited) && now.Sub(r.ReadAt) < reuseWithin
}

// capCounts counts the reads each session started in the last hour. It
// lives in memory only: a warden restart gives every session its reads
// again, which is the cap's whole cost.
type capCounts struct{ at map[string][]time.Time }

// count is how many reads key started in the hour before now; older ones of
// every key are dropped.
func (c *capCounts) count(key string, now time.Time) int {
	since := now.Add(-capWindow)
	for k, ts := range c.at {
		i := 0
		for i < len(ts) && !ts[i].After(since) {
			i++
		}
		switch {
		case i == len(ts):
			delete(c.at, k)
		case i > 0:
			c.at[k] = append([]time.Time(nil), ts[i:]...)
		}
	}
	return len(c.at[key])
}

// add counts a read key started at now.
func (c *capCounts) add(key string, now time.Time) {
	if c.at == nil {
		c.at = map[string][]time.Time{}
	}
	c.at[key] = append(c.at[key], now)
}
