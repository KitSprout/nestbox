package reports_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/reportdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/reports"
	"nestbox/internal/textfmt"
)

func TestTheCostIsGivenToTheMillionthAndNotKnownWhereAPartOfItIsNot(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	hour := w.Clock.Now().Add(-3 * time.Hour)
	row := func(org, model string, d time.Duration, usd ...float64) {
		r := reportdoc.Counted{Organization: org, Tokens: reportdoc.Tokens{Hour: at(hour.Add(d)), Model: model, Calls: 1}}
		if len(usd) > 0 {
			r.CostUSD = &usd[0]
		}
		w.rows = append(w.rows, r)
	}
	row("org-w", "large", 0, 1234.5678914)
	row("org-w", "large", time.Hour, 0.1+0.2)
	row("org-w", "small", 0, 0.0000011)
	row("org-w", "nano", 0, 0.0000004)
	row("org-w", "half", 0, 2)
	row("org-w", "half", time.Hour)
	// Two organisations nobody was logged in to are one row.
	row("", "pair", 0, 0.1)
	row("org-x", "pair", 0, 0.2)
	row("", "torn", 0, 0.1)
	row("org-x", "torn", 0)
	answer := w.Call(coretest.Terminal(), true, extension.OpReport, extension.ReportArgs{})
	doc := string(answer.Data)
	for _, want := range []string{`"cost_usd":1234.567891}`, `"cost_usd":0.3}`, `"cost_usd":0.000001}`, `"cost_usd":0}`, `"cost_usd":2}`, `"cost_usd":null}`} {
		if !strings.Contains(doc, want) {
			t.Errorf("no %s in\n%s", want, doc)
		}
	}
	if n := strings.Count(doc, `"cost_usd"`); n != 8 {
		t.Errorf("%d rows, want 8", n)
	}
	text := ""
	for _, d := range w.W.Declarations() {
		for _, c := range d.Commands() {
			if d.Module() == reports.Name && c.Name == "report" {
				var out bytes.Buffer
				if err := c.Render(answer.Data, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
					t.Fatal(err)
				}
				text = out.String()
			}
		}
	}
	got := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if cells := strings.Split(line, "  "); len(cells) == 8 {
			got[cells[1]] = cells[7]
		}
	}
	for model, want := range map[string]string{"MODEL": "COST USD", "large": "1234.87", "small": "0.00", "half": "-", "pair": "0.30", "torn": "-"} {
		if got[model] != want {
			t.Errorf("%s: %q, want %q in\n%s", model, got[model], want, text)
		}
	}
}
