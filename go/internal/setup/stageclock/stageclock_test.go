package stageclock

import (
	"testing"
	"time"

	"nestbox/internal/switchlog"
)

func TestAStageHasItsLimit(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_800_000_000, 0)
	for name, c := range map[string]struct {
		j    switchlog.Journal
		want time.Duration
	}{
		"any":                              {switchlog.Journal{Stage: switchlog.StageBackup}, 20 * time.Minute},
		"a conversion":                     {switchlog.Journal{Stage: switchlog.StageConvert}, 20 * time.Minute},
		"by way of two releases":           {switchlog.Journal{Stage: switchlog.StageConvert, ByWay: []string{"1", "2"}}, 50 * time.Minute},
		"the backup before that":           {switchlog.Journal{Stage: switchlog.StageBackup, ByWay: []string{"1", "2"}}, 20 * time.Minute},
		"a warden on trial":                {switchlog.Journal{Stage: switchlog.StageWarden, Trial: &switchlog.Trial{Seconds: 3600}}, 80 * time.Minute},
		"the keeper of an update on trial": {switchlog.Journal{Stage: switchlog.StageStart, Caller: switchlog.CallerAutomatic, Trial: &switchlog.Trial{Seconds: 3600}}, 80 * time.Minute},
		"the start after the trial":        {switchlog.Journal{Stage: switchlog.StageStart, Trial: &switchlog.Trial{Seconds: 3600}}, 20 * time.Minute},
	} {
		var clk Clock
		if _, over := clk.Over(&c.j, now); over {
			t.Errorf("%s: over at once", name)
		}
		if _, over := clk.Over(&c.j, now.Add(c.want-time.Second)); over {
			t.Errorf("%s: over a second before %s", name, c.want)
		}
		if limit, over := clk.Over(&c.j, now.Add(c.want)); !over || limit != c.want {
			t.Errorf("%s: limit %s, over %v; want %s", name, limit, over, c.want)
		}
	}
}

// Another stage, another attempt and another switch have a time of their own,
// and a wait for something else counts for nothing.
func TestWhatBeginsTheTimeAnew(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_800_000_000, 0)
	j := func(change func(*switchlog.Journal)) *switchlog.Journal {
		j := &switchlog.Journal{ID: "a", Stage: switchlog.StageStart, Trial: &switchlog.Trial{Attempts: 1}}
		change(j)
		return j
	}
	for name, change := range map[string]func(*switchlog.Journal){
		"another stage":   func(j *switchlog.Journal) { j.Stage = switchlog.StageDone },
		"another attempt": func(j *switchlog.Journal) { j.Trial.Attempts = 2 },
		"another switch":  func(j *switchlog.Journal) { j.ID = "b" },
		"it waits":        func(j *switchlog.Journal) { j.WaitingFor = &switchlog.Waiting{What: "backup"} },
	} {
		var clk Clock
		clk.Over(j(func(*switchlog.Journal) {}), now)
		if _, over := clk.Over(j(change), now.Add(Limit)); over {
			t.Errorf("%s: the time went on", name)
		}
	}
	var clk Clock
	clk.Over(j(func(*switchlog.Journal) {}), now)
	if _, over := clk.Over(j(func(*switchlog.Journal) {}), now.Add(Limit)); !over {
		t.Error("the same attempt has no end")
	}
}
