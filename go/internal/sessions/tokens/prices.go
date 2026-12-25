package tokens

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// Prices are what the models' calls cost at the API, by the model's id, as
// Claude Code keeps them in its global state file. Neither they nor their form
// are documented, and nothing says of what day they are.
type Prices map[string]modelPrices

// rates are prices in US dollars: of a million tokens, and of one web search.
// One that is not there is nil.
type rates struct {
	Input        *float64 `json:"inputTokens"`
	Output       *float64 `json:"outputTokens"`
	CacheWrite5m *float64 `json:"promptCacheWriteTokens"`
	CacheWrite1h *float64 `json:"promptCacheWrite1hTokens"`
	CacheRead    *float64 `json:"promptCacheReadTokens"`
	Search       *float64 `json:"webSearchRequests"`
}

type modelPrices struct {
	rates
	Fast *rates `json:"fast"` // of the fast mode
	Long *struct {
		rates
		Above *int64 `json:"abovePromptTokens"`
	} `json:"longPrompt"` // of a call whose prompt is above so many tokens
}

// rateMax is above every price there can be: a higher one is not in the form
// known.
const rateMax = 10000

// The speeds a call can say it was made at.
const (
	speedStandard = "standard"
	speedFast     = "fast"
)

// ReadPrices reads the prices from Claude Code's global state file. A model
// whose prices have another form is left out.
func ReadPrices(path string) (Prices, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Models map[string]json.RawMessage `json:"additionalModelCostsCache"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		return nil, fmt.Errorf("the prices have a form that is not known: %w", err)
	}
	if file.Models == nil {
		return nil, errors.New("the file holds no prices")
	}
	out := Prices{}
	for id, raw := range file.Models {
		var m modelPrices
		if json.Unmarshal(raw, &m) == nil {
			out[id] = m
		}
	}
	return out, nil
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
	at := m.rates
	switch {
	case k.speed == speedStandard && long:
		at = m.Long.rates
	case k.speed == speedStandard:
	case k.speed == speedFast && !long && m.Fast != nil:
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
