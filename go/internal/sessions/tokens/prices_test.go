package tokens

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// madeUp are prices no model has. "large" has a fast mode, "small" costs more
// above 1,000 tokens of a prompt, "both" has the two, "bare" lacks a price.
const madeUp = `{"numStartups": 3, "additionalModelCostsCache": {
	"large": {"inputTokens": 100, "outputTokens": 1000, "promptCacheWriteTokens": 200, "promptCacheWrite1hTokens": 400,
		"promptCacheReadTokens": 10, "webSearchRequests": 0.5, "newTokens": {"any": "thing"},
		"fast": {"inputTokens": 300, "outputTokens": 3000, "promptCacheWriteTokens": 600, "promptCacheWrite1hTokens": 1200, "promptCacheReadTokens": 30}},
	"small": {"inputTokens": 1, "outputTokens": 10, "promptCacheWriteTokens": 2, "promptCacheWrite1hTokens": 4,
		"promptCacheReadTokens": 0.5, "webSearchRequests": 0.5,
		"longPrompt": {"abovePromptTokens": 1000, "inputTokens": 5, "outputTokens": 50, "promptCacheWriteTokens": 10,
			"promptCacheWrite1hTokens": 20, "promptCacheReadTokens": 2.5, "webSearchRequests": 0.75}},
	"both": {"inputTokens": 1, "outputTokens": 10, "promptCacheReadTokens": 1, "fast": {"inputTokens": 2, "outputTokens": 20, "promptCacheReadTokens": 2},
		"longPrompt": {"abovePromptTokens": 1000, "inputTokens": 5, "outputTokens": 50, "promptCacheReadTokens": 5}},
	"bare": {"inputTokens": 1, "outputTokens": 10},
	"boundless": {"inputTokens": 1, "outputTokens": 10, "longPrompt": {"inputTokens": 5, "outputTokens": 50}},
	"text": {"inputTokens": "1", "outputTokens": 10},
	"negative": {"inputTokens": -1, "outputTokens": 10},
	"huge": {"inputTokens": 1e300, "outputTokens": 10}
}}`

// priceFile writes the file Claude Code keeps the prices in.
func priceFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".claude.json")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func pricesOf(t *testing.T, text string) Prices {
	t.Helper()
	p, err := ReadPrices(priceFile(t, text))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// with is a call's line with its speed and its web searches.
func with(line, speed, searches string) string {
	return strings.Replace(line, `"usage":{`, `"usage":{"speed":`+speed+`,"server_tool_use":`+searches+`,`, 1)
}

func priced(t *testing.T, r *Reader, root string, p Prices) []Row {
	t.Helper()
	counted, err := r.Count(context.Background(), root, Period{From: nine, To: nine.Add(time.Hour)}, p)
	rows := counted.Rows
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// costs says whether a row's cost is want; NaN: it is not known.
func costs(r Row, want float64) bool {
	if r.CostUSD == nil || math.IsNaN(want) {
		return r.CostUSD == nil && math.IsNaN(want)
	}
	return math.Abs(*r.CostUSD-want) < 1e-9
}

const (
	standard = `"standard"`
	noSearch = `{"web_search_requests":0,"web_fetch_requests":4}`
)

func TestACallIsReckonedAtThePricesOfItsModelItsSpeedAndThePromptsLength(t *testing.T) {
	prices := pricesOf(t, madeUp)
	unknown := math.NaN()
	call := func(model string, in, out, w5, w1h, read int) string {
		return answer("m1", "s1", at(0), model, in, out, w5, w1h, read)
	}
	for _, c := range []struct {
		name, line, speed, searches string
		want                        float64
	}{
		{"each kind at its price", call("large", 1000, 2000, 3000, 4000, 5000), standard, noSearch, 0.1 + 2 + 0.6 + 1.6 + 0.05},
		{"fast", call("large", 1000, 2000, 3000, 4000, 5000), `"fast"`, noSearch, 0.3 + 6 + 1.8 + 4.8 + 0.15},
		{"web searches", call("large", 1000, 0, 0, 0, 0), standard, `{"web_search_requests":3}`, 0.1 + 1.5},
		{"web searches in the fast mode, whose prices name none", call("large", 1000, 0, 0, 0, 0), `"fast"`, `{"web_search_requests":3}`, unknown},
		{"nothing said of web searches", call("large", 1000, 0, 0, 0, 0), standard, `null`, 0.1},
		{"a prompt at the bound", call("small", 100, 1000, 200, 300, 400), standard, `{"web_search_requests":1}`, 0.0001 + 0.01 + 0.0004 + 0.0012 + 0.0002 + 0.5},
		{"a prompt above it", call("small", 101, 1000, 200, 300, 400), standard, `{"web_search_requests":1}`, 0.000505 + 0.05 + 0.002 + 0.006 + 0.001 + 0.75},
		{"much written and little asked", call("small", 1000, 5000, 0, 0, 0), standard, noSearch, 0.001 + 0.05},
		{"a long prompt in the fast mode", call("both", 1001, 1, 0, 0, 0), `"fast"`, noSearch, unknown},
		{"a short one in it", call("both", 1000, 1, 0, 0, 0), `"fast"`, noSearch, 0.002 + 0.00002},
		{"a model without a fast mode", call("small", 1, 1, 0, 0, 0), `"fast"`, noSearch, unknown},
		{"another speed", call("large", 1, 1, 0, 0, 0), `"slow"`, noSearch, unknown},
		{"a speed in another form", call("large", 1, 1, 0, 0, 0), `{"mode":"fast"}`, noSearch, unknown},
		{"web searches in another form", call("large", 1, 1, 0, 0, 0), standard, `"none"`, unknown},
		{"a model without prices", call("other", 1, 1, 0, 0, 0), standard, noSearch, unknown},
		{"a price missing that it needs", call("bare", 1000, 1000, 0, 0, 1), standard, noSearch, unknown},
		{"a price missing that it does not need", call("bare", 1000, 1000, 0, 0, 0), standard, noSearch, 0.001 + 0.01},
		{"a long prompt's prices without their bound", call("boundless", 1, 1, 0, 0, 0), standard, noSearch, unknown},
		{"a price that is a text", call("text", 1, 1, 0, 0, 0), standard, noSearch, unknown},
		{"a negative price", call("negative", 1, 1, 0, 0, 0), standard, noSearch, unknown},
		{"a price beyond all sense", call("huge", 1, 1, 0, 0, 0), standard, noSearch, unknown},
		{"a negative figure", call("large", -5, 1, 0, 0, 0), standard, noSearch, unknown},
	} {
		root := projects(t, map[string][]string{"p/s1.jsonl": {with(c.line, c.speed, c.searches)}})
		rows := priced(t, new(Reader), root, prices)
		if len(rows) != 1 || rows[0].Calls != 1 {
			t.Errorf("%s: the tokens are given all the same: %+v", c.name, rows)
		} else if !costs(rows[0], c.want) {
			t.Errorf("%s: want %g, got %+v", c.name, c.want, rows[0].CostUSD)
		}
	}
	// A line that does not say its speed.
	root := projects(t, map[string][]string{"p/s1.jsonl": {call("large", 1, 1, 0, 0, 0)}})
	if rows := priced(t, new(Reader), root, prices); len(rows) != 1 || rows[0].CostUSD != nil {
		t.Errorf("without a speed: %+v", rows)
	}
}

func TestARowsCostIsThatOfItsCallsAndNotKnownWhenOneIsNot(t *testing.T) {
	line := func(id, model string, in int, speed string) string {
		return with(answer(id, "s1", at(0), model, in, 0, 0, 0, 0), speed, noSearch)
	}
	root := projects(t, map[string][]string{"p/s1.jsonl": {
		// Together their prompts are above the bound, each by itself is not.
		line("m1", "small", 900, standard), line("m2", "small", 900, standard), line("m3", "small", 2000, standard),
		line("m4", "large", 1000, standard), line("m5", "large", 1000, `"slow"`), line("m6", "large", 1000, standard),
		// The figures of a call are those of its last line, its speed too.
		line("m7", "both", 500, standard), line("m7", "both", 600, `"fast"`),
	}})
	rows := priced(t, new(Reader), root, pricesOf(t, madeUp))
	if len(rows) != 3 || !costs(rows[0], 0.0012) || !costs(rows[1], math.NaN()) || rows[1].Input != 3000 || !costs(rows[2], 0.0018+0.01) {
		t.Fatalf("%+v", rows)
	}
}

func TestAKeptCallIsReckonedAtThePricesOfNow(t *testing.T) {
	root := projects(t, map[string][]string{"p/s1.jsonl": {with(answer("m1", "s1", at(0), "one", 1000, 0, 0, 0, 0), standard, noSearch)}})
	r := &Reader{}
	price := func(usd string) Prices {
		return pricesOf(t, `{"additionalModelCostsCache":{"one":{"inputTokens":`+usd+`}}}`)
	}
	for _, c := range []struct {
		prices Prices
		want   float64
	}{{price("100"), 0.1}, {price("200"), 0.2}, {nil, math.NaN()}, {price("50"), 0.05}} {
		if rows := priced(t, r, root, c.prices); len(rows) != 1 || !costs(rows[0], c.want) {
			t.Fatalf("want %g, got %+v", c.want, rows)
		}
	}
}

func TestPricesThatCannotBeReadAreAnErrorAndNone(t *testing.T) {
	for name, text := range map[string]string{
		"no field":     `{"numStartups": 3}`,
		"null":         `{"additionalModelCostsCache": null}`,
		"a list":       `{"additionalModelCostsCache": [1, 2]}`,
		"a broken one": `{"additionalModelCostsCache": {"large": {"inpu`,
		"empty":        ``,
	} {
		if p, err := ReadPrices(priceFile(t, text)); err == nil || p != nil {
			t.Errorf("%s: %v, %v", name, p, err)
		}
	}
	if p, err := ReadPrices(filepath.Join(t.TempDir(), "none")); err == nil || p != nil {
		t.Errorf("no file: %v, %v", p, err)
	}
	// One model in another form leaves the others.
	if p := pricesOf(t, madeUp); len(p) == 0 || p["large"].Input == nil {
		t.Errorf("%+v", p)
	}
}
