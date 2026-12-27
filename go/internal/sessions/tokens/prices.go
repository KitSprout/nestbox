package tokens

import (
	"os"

	"nestbox/internal/claudetext"
)

// Prices are what the models' calls cost at the API, by the model's id, as
// Claude Code keeps them in its global state file. Neither they nor their form
// are documented, and nothing says of what day they are.
type Prices map[string]claudetext.ModelPrices

// rateMax is above every price there can be: a higher one is not in the form
// known.
const rateMax = 10000

// ReadPrices reads the prices from Claude Code's global state file. A model
// whose prices have another form is left out.
func ReadPrices(path string) (Prices, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return claudetext.ParsePrices(b)
}

// cost is what a call costs in US dollars; known is false when a price it
// needs is missing.
func (p Prices) cost(k *call) (usd float64, known bool) {
	m, known := p[k.model]
	if !known {
		return 0, false
	}
	u := k.used
	if m.Long != nil && m.Long.Above == nil {
		return 0, false
	}
	long := m.Long != nil && u.Input+u.CacheWrite5m+u.CacheWrite1h+u.CacheRead > *m.Long.Above
	at := m.Rates
	switch {
	case k.speed == claudetext.SpeedStandard && long:
		at = m.Long.Rates
	case k.speed == claudetext.SpeedStandard:
	case k.speed == claudetext.SpeedFast && !long && m.Fast != nil:
		at = *m.Fast
	default:
		return 0, false
	}
	const million = 1e6
	for _, part := range []struct {
		n    int64
		rate *float64
		per  float64
	}{
		{u.Input, at.Input, million}, {u.Output, at.Output, million}, {u.CacheWrite5m, at.CacheWrite5m, million},
		{u.CacheWrite1h, at.CacheWrite1h, million}, {u.CacheRead, at.CacheRead, million}, {k.searches, at.Search, 1},
	} {
		if part.n == 0 {
			continue
		}
		if part.n < 0 || part.rate == nil || *part.rate < 0 || *part.rate > rateMax {
			return 0, false
		}
		usd += float64(part.n) * *part.rate / part.per
	}
	return usd, true
}
