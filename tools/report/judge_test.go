package main

import (
	"strings"
	"testing"
	"time"
)

var (
	zone = time.FixedZone("", 8*3600)
	noon = time.Date(2026, 12, 22, 12, 0, 0, 0, zone)
)

func ago(d time.Duration) time.Time { return noon.Add(-d) }

func until(d time.Duration) *time.Time { t := ago(d); return &t }

// whole is a host with every source, on which nothing is wrong.
func whole() *sources {
	s := &sources{from: ago(48 * time.Hour), status: &hostStatus{}, history: []folderDay{{Day: "2026-12-21", Folder: "web", Restarts: 2}},
		events: []event{}, hooks: &hookCounts{Sent: 1200, Kept: 3}, disk: []disk{{"Logs", 3.2}, {"Database", 12}}}
	s.status.Host, s.status.Nestbox.Version, s.status.Claude.Version = "studio", "0.3.0", "2.1.353"
	s.status.Folders = append(s.status.Folders, folderNow{"web", 536})
	s.states = []folderState{
		{Folder: "web", Since: ago(13 * time.Hour), State: "online"},
		{Folder: "web", Since: ago(13*time.Hour + 5*time.Minute), Until: until(13 * time.Hour), State: "down", Reason: "not_reachable"},
		{Folder: "web", Since: ago(72 * time.Hour), Until: until(13*time.Hour + 5*time.Minute), State: "online"},
	}
	s.ops = []op{{"status", 1900, 0.4, 0.9, 12}, {"usage", 30, 1188, 1282.4, 1798}}
	for h := 48; h >= 0; h-- {
		s.own = append(s.own, ownRecord{ago(time.Duration(h) * time.Hour), 30e6, 20e6, float64(3600 * (49 - h))})
	}
	old, change := &perfTimes{4, 4.4, 200}, 1.5
	s.perf = &perfFile{Schema: 1, OS: "linux"}
	s.perf.Old.Ref, s.perf.New.Commit = "v0.3.0", "abc1234"
	for _, n := range []string{"hook Stop", "nestbox status"} {
		s.perf.Cases = append(s.perf.Cases, s.perfCase(n, old, perfTimes{4.1, 4.6, 200}, &change, ""))
	}
	s.perf.Cases = append(s.perf.Cases, s.perfCase("nestbox notes list", nil, perfTimes{6, 6.5, 200}, nil, "new"))
	s.tests = &testFile{Schema: 1, OS: "linux", Commit: "abc1234", Runs: []testRun{
		{Kind: "plain", Passed: 2229, Skipped: 59, Seconds: 70, Budget: 90, Packages: []testPackage{
			{"nestbox/internal/core", 5, 10}, {"nestbox/internal/events", 1.7, 2}, {"nestbox/internal/clock", 0.1, 2}}},
		{Kind: "integration", Passed: 59, Seconds: 80, Budget: 300}}}
	return s
}

func (s *sources) perfCase(name string, old *perfTimes, now perfTimes, change *float64, verdict string) (c struct {
	Name      string     `json:"name"`
	Old       *perfTimes `json:"old"`
	New       perfTimes  `json:"new"`
	ChangeMS  *float64   `json:"change_ms"`
	ChangePct *float64   `json:"change_pct"`
	Verdict   string     `json:"verdict"`
}) {
	c.Name, c.Old, c.New, c.ChangePct, c.Verdict = name, old, now, change, verdict
	return c
}

func aspectOf(p *page, id string) aspect {
	for _, a := range p.Aspects {
		if a.ID == id {
			return a
		}
	}
	return aspect{}
}

func TestAHostOnWhichNothingIsWrongIsGoodInEveryAspect(t *testing.T) {
	p := judge(whole(), noon)
	for id, text := range map[string]string{
		"use":       "Online 99.8% of the time, nothing lost.",
		"speed":     "Hooks take 4 ms. Nothing got noticeably slower since v0.3.0.",
		"resources": "50 MB of memory, 0.10% of one core.",
		"tests":     "All pass, within their time budgets.",
	} {
		if a := aspectOf(p, id); a.State != good || a.Text != text {
			t.Errorf("%s: %s, %q; want %q", id, a.State, a.Text, text)
		}
	}
	if want := "studio, nestbox 0.3.0, Claude Code 2.1.353. Made 2026-12-22 12:00 (+08:00), covering 2026-12-20 12:00 to now."; p.Head != want {
		t.Errorf("head %q", p.Head)
	}
}

func TestEachThingThatIsWrongAsksForALookAndSaysWhat(t *testing.T) {
	for name, c := range map[string]struct {
		id, says string
		spoil    func(*sources)
	}{
		"offline": {"use", "Online only 93.7% of the time.", func(s *sources) {
			s.states[1].Since, s.states[2].Until = ago(16*time.Hour), until(16*time.Hour)
		}},
		"restarts":     {"use", "1 unplanned restart.", func(s *sources) { s.history[0].Unplanned = 1 }},
		"lost signals": {"use", "2 hook signals lost.", func(s *sources) { s.hooks.Lost = 2 }},
		"open events":  {"use", "1 event open.", func(s *sources) { s.events = []event{{State: "open", CreatedAt: ago(time.Hour)}} }},
		"a slow hook":  {"speed", "A hook takes 120 ms in 5 of 100 runs.", func(s *sources) { s.perf.Cases[0].New.High = 120 }},
		"slower": {"speed", "Slower than v0.3.0: nestbox status.", func(s *sources) {
			s.perf.Cases[1].Verdict = "slower"
		}},
		"memory": {"resources", "It takes 170 MB of memory.", func(s *sources) { s.own[48].Warden = 150e6 }},
		"processor": {"resources", "The warden takes 5.0% of one core.", func(s *sources) {
			for i := range s.own {
				s.own[i].CPU *= 50
			}
		}},
		"growing": {"resources", "The warden's memory grew from 30 MB to 60 MB.", func(s *sources) {
			for i := 25; i < 49; i++ {
				s.own[i].Warden = 60e6
			}
		}},
		"a failed test": {"tests", "Unit and component tests: 1 failed.", func(s *sources) { s.tests.Runs[0].Failed = 1 }},
		"a full budget": {"tests", "Close to their time budget: events 95%.", func(s *sources) { s.tests.Runs[0].Packages[1].Seconds = 1.9 }},
	} {
		s := whole()
		c.spoil(s)
		p := judge(s, noon)
		for _, a := range p.Aspects {
			switch {
			case a.ID == c.id && (a.State != look || a.Text != c.says):
				t.Errorf("%s: %s, %q; want %q", name, a.State, a.Text, c.says)
			case a.ID != c.id && a.State != good:
				t.Errorf("%s: %s is %s too: %q", name, a.ID, a.State, a.Text)
			}
		}
	}
}

func TestTheHooksTileTellsWhyASignalWasNotSentAtOnce(t *testing.T) {
	s := whole()
	s.hooks = &hookCounts{Sent: 1200, Kept: 3, NoAnswer: 2, Refused: 1}
	want := "1,203 taken, 3 of them kept and read later (2 had no answer in time); 1 refused, from a Claude Code that nestbox does not keep"
	found := false
	for _, x := range judge(s, noon).Use.Tiles {
		if x.Label == "Hook signals lost" {
			if found = true; x.Note != want {
				t.Errorf("%q", x.Note)
			}
		}
	}
	if !found {
		t.Error("no tile of the hook signals")
	}
}

func TestHooksOfDifferentTimesAreGivenAsARange(t *testing.T) {
	s := whole()
	s.perf.Cases[1].Name, s.perf.Cases[1].New.Median = "hook SessionStart", 5.8
	if a := aspectOf(judge(s, noon), "speed"); !strings.HasPrefix(a.Text, "Hooks take 4 to 6 ms.") {
		t.Errorf("%q", a.Text)
	}
}

func TestAMissingSourceIsNotTakenForAGoodResult(t *testing.T) {
	for id, spoil := range map[string]func(*sources){
		"use":       func(s *sources) { s.status = nil },
		"speed":     func(s *sources) { s.perf = nil },
		"resources": func(s *sources) { s.own = nil },
		"tests":     func(s *sources) { s.tests = nil },
	} {
		s := whole()
		spoil(s)
		s.missing = []string{id + ": gone"}
		p := judge(s, noon)
		for _, a := range p.Aspects {
			if want := map[bool]string{true: unmeasured, false: good}[a.ID == id]; a.State != want {
				t.Errorf("without %s: %s is %s, %q", id, a.ID, a.State, a.Text)
			}
		}
		if b, err := render(p); err != nil || len(p.Missing) != 1 || !strings.Contains(string(b), id+": gone") {
			t.Errorf("without %s: %v, missing %q, on the page: %v", id, err, p.Missing, strings.Contains(string(b), id+": gone"))
		}
	}
	p := judge(&sources{from: ago(time.Hour)}, noon)
	for _, a := range p.Aspects {
		if a.State != unmeasured {
			t.Errorf("with nothing at all %s is %s", a.ID, a.State)
		}
	}
}

func TestAFoldersDaysAreCutAtMidnightOfTheHostsZone(t *testing.T) {
	days := daysOf(whole().states, ago(48*time.Hour), noon)
	if len(days) != 3 || days[0].Day != "2026-12-20" || days[2].Day != "2026-12-22" {
		t.Fatalf("days %+v", days)
	}
	if s := days[0].Segments; len(s) != 1 || s[0].A != 0.5 || s[0].B != 1 || s[0].Text != "12:00 to 24:00, 12 h" {
		t.Errorf("the first day %+v", s)
	}
	d := days[1]
	if d.Down != 300 || d.Online < 23.9 || d.Online > 23.95 || len(d.Segments) != 3 {
		t.Errorf("the second day %+v", d)
	}
	if last := d.Segments[2]; last.State != "down" || last.Text != "22:55 to 23:00, 5 min: not reachable" {
		t.Errorf("the short one is not drawn last: %+v", d.Segments)
	}
	if s := days[2].Segments; len(s) != 1 || s[0].A != 0 || s[0].B != 0.5 {
		t.Errorf("today %+v", s)
	}
}

func TestATimeTheFolderWasTurnedOffIsNotCountedAsOfflineAndAMissingOneIs(t *testing.T) {
	on, off := stretch([]folderState{{State: "online", Since: ago(2 * time.Hour), Until: until(time.Hour)},
		{State: "disabled", Since: ago(time.Hour), Until: until(30 * time.Minute)}, {State: "missing", Since: ago(30 * time.Minute)}}, ago(3*time.Hour), noon)
	if on != time.Hour || off != 30*time.Minute {
		t.Errorf("online %v, not %v", on, off)
	}
}

func TestTheProcessorShareGoesOverARestartOfTheWarden(t *testing.T) {
	h := time.Hour
	own := []ownRecord{{ago(3 * h), 1, 1, 90000}, {ago(2 * h), 1, 1, 126000}, {ago(h), 1, 1, 10}, {ago(0), 1, 1, 36010}}
	if share, ok := processor(own); !ok || share != 1 {
		t.Errorf("%v%% %v, want 1%%", share, ok)
	}
	if _, ok := processor(own[:1]); ok {
		t.Error("one record gives a share")
	}
}

func TestTheTrendMarksTheHoursWithoutARecord(t *testing.T) {
	s := whole()
	s.own = append(s.own[:10], s.own[20:]...)
	var gaps []int
	for i, r := range judge(s, noon).Resources.Trend {
		if r.Gap {
			gaps = append(gaps, i)
		}
	}
	if len(gaps) != 1 || gaps[0] != 10 {
		t.Errorf("gaps at %v", gaps)
	}
}

func TestNoTextOfTheHostCanEndThePagesScript(t *testing.T) {
	s := whole()
	s.states[0].Folder = "</script><b>x"
	b, err := render(judge(s, noon))
	if err != nil {
		t.Fatal(err)
	}
	if page := string(b); strings.Contains(page, "<b>x") || strings.Contains(page, "/*DATA*/") || strings.Count(page, "</script>") != 1 {
		t.Error("the text stands in the page as it is")
	}
}

func TestWordsForNumbersAndTimes(t *testing.T) {
	for got, want := range map[string]string{
		number(0): "0", number(999): "999", number(12345): "12,345", number(1234567): "1,234,567",
		spell(0): "0 s", spell(261 * time.Second): "4 min 21 s", spell(48 * time.Hour): "2 d", spell(59*time.Hour + 30*time.Minute): "2 d 11 h",
		megabytes(3.24): "3.2 MB", megabytes(1500): "1,500 MB", millis(0.412): "0.41", millis(1282.4): "1,282",
		count(1, "event"): "1 event", count(2, "event"): "2 events",
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestUseIsNotGoodWhenAPartOfItWasNotRead(t *testing.T) {
	s := whole()
	s.states, s.useGaps = nil, []string{"when folders were online"}
	if a := aspectOf(judge(s, noon), "use"); a.State != unmeasured || !strings.Contains(a.Text, "when folders were online") {
		t.Errorf("without the states: %s %q", a.State, a.Text)
	}
	s.hooks = &hookCounts{Lost: 1}
	if a := aspectOf(judge(s, noon), "use"); a.State != look {
		t.Errorf("what was found wrong stays: %s %q", a.State, a.Text)
	}
}

func TestAGateRunWithoutTheRaceTestsSaysSo(t *testing.T) {
	const said = "The tests with the race detector were left out."
	for _, race := range []bool{false, true} {
		runs := []testRun{{Kind: "plain", Passed: 3}}
		if race {
			runs = append(runs, testRun{Kind: "race", Passed: 3})
		}
		p := &page{}
		judgeTests(p, &sources{tests: &testFile{Runs: runs}})
		if strings.Contains(p.Tests.Ran, said) == race {
			t.Errorf("race run there: %v; said %q", race, p.Tests.Ran)
		}
	}
}
