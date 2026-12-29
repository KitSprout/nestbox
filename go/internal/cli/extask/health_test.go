package extask

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

func TestTheMenuChoosesWhenTheHealthCheckRuns(t *testing.T) {
	m, err := manifest.Parse([]byte(`{"interface": 2, "name": "share", "version": "1.0.0", "brief": "b", "service": {"run": ["sh"]}, "health": {"run": ["sh"]}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	menuOf := func(every time.Duration, keys string) (Answers, string) {
		t.Helper()
		var drawn strings.Builder
		k := Asker{Home: "/home/u", Keys: strings.NewReader(keys), Screen: textfmt.NewScreen(&drawn, 100), Service: true}
		a, ok := k.Menu("share", m, &extension.Installed{Name: "share", Manifest: m, Record: extension.Record{HealthEvery: every, ServiceAsked: true}})
		if !ok {
			t.Fatalf("cancelled:\n%s", drawn.String())
		}
		return a, drawn.String()
	}
	a, drawn := menuOf(0, enter+down+enter+enter+down+down+enter) // the interval that is proposed
	if a.HealthEvery != 10*time.Minute || !strings.Contains(drawn, "Checks that it works") || !strings.Contains(drawn, "when it is looked at") {
		t.Errorf("%s\n%s", a.HealthEvery, drawn)
	}
	if rows := (Asker{}).Rows(m, a); rows[0] != [2]string{"Checks that it works", "every 10m"} || rows[1][0] != "Runs its background service" {
		t.Errorf("rows %v", rows)
	}
	if a, _ := menuOf(time.Hour, enter+up+enter+down+down+enter); a.HealthEvery != 0 {
		t.Errorf("back to a look: %s", a.HealthEvery)
	}
	if a, _ := menuOf(time.Hour, down+down+enter); a.HealthEvery != time.Hour {
		t.Errorf("left alone: %s", a.HealthEvery)
	}
}
