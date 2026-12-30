package main

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// The limits an aspect is judged by; the page names them.
const (
	onlineLeast    = 99.0  // percent of the time online
	hookMost       = 100.0 // ms, p95: a longer wait is noticed
	memoryMost     = 150.0 // MB, the warden and the keeper together
	processorMost  = 2.0   // percent of one core, the warden
	growthShare    = 1.5   // the last day's memory against the first day's ...
	growthLeast    = 20.0  // ... and MB more
	budgetNear     = 90.0  // percent of a time budget
	slowestShown   = 8
	packagesShown  = 8
	recordsApart   = 90 * time.Minute // own figures further apart have a gap between them
	growthNeedDays = 2                // days of records before growth is judged
)

// The states of an aspect.
const (
	good       = "good"
	look       = "look"
	unmeasured = "none"
)

type aspect struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	Text  string `json:"text"`
}

type tile struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Note  string `json:"note"`
}

// page is everything the page shows; the page's script only draws it. A
// part without its source is null and its reason is in Missing.
type page struct {
	Head    string   `json:"head"`
	Aspects []aspect `json:"aspects"`
	Limits  struct {
		Use       string `json:"use"`
		Speed     string `json:"speed"`
		Resources string `json:"resources"`
		Tests     string `json:"tests"`
	} `json:"limits"`
	Use struct {
		Tiles   []tile       `json:"tiles"`
		Folders []folderPart `json:"folders"`
	} `json:"use"`
	Speed struct {
		Compared string     `json:"compared"`
		Against  string     `json:"against"`
		Cases    []caseRow  `json:"cases"`
		Requests [][]string `json:"requests"`
		Kinds    int        `json:"kinds"`
	} `json:"speed"`
	Resources struct {
		Tiles  []tile     `json:"tiles"`
		Trend  []trendRow `json:"trend"`
		Memory []bar      `json:"memory"`
		Disk   []bar      `json:"disk"`
	} `json:"resources"`
	Tests struct {
		Ran      string       `json:"ran"`
		Tiles    []tile       `json:"tiles"`
		Packages []packageRow `json:"packages"`
	} `json:"tests"`
	Missing []string `json:"missing"`
}

type folderPart struct {
	Name string    `json:"name"`
	Days []dayPart `json:"days"`
}

type dayPart struct {
	Day      string    `json:"day"`
	Segments []segment `json:"segments"`
	Online   float64   `json:"online_h"`
	Starting float64   `json:"starting_s"`
	Down     float64   `json:"down_s"`
}

// segment is a stretch of one state in one day; A and B are shares of the day.
type segment struct {
	A     float64 `json:"a"`
	B     float64 `json:"b"`
	State string  `json:"state"`
	Text  string  `json:"text"`
}

type caseRow struct {
	Name      string   `json:"name"`
	OldMedian *float64 `json:"old50"`
	OldHigh   *float64 `json:"old95"`
	Median    float64  `json:"new50"`
	High      float64  `json:"new95"`
	Change    *float64 `json:"change"` // percent
	Runs      int      `json:"runs"`
	Slower    bool     `json:"slower"`
}

type trendRow struct {
	At     string  `json:"at"` // for a person
	X      float64 `json:"x"`  // share of the time shown
	Warden float64 `json:"warden"`
	Keeper float64 `json:"keeper"`
	Gap    bool    `json:"gap"` // the records before it stopped for a while
}

type bar struct {
	Name string  `json:"name"`
	MB   float64 `json:"mb"`
	Own  bool    `json:"own"`
}

type packageRow struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
	Budget  float64 `json:"budget"`
	Share   float64 `json:"share"` // percent of the budget
	Near    bool    `json:"near"`  // marked: at budgetNear or more
}

// judge makes the page out of the sources: every figure, and for each
// aspect whether it is good or something needs a look.
func judge(s *sources, now time.Time) *page {
	p := &page{Missing: append([]string{}, s.missing...)}
	p.Head = fmt.Sprintf("Made %s, covering %s to now.", now.Format("2006-01-02 15:04 (-07:00)"), s.from.In(now.Location()).Format("2006-01-02 15:04"))
	if s.status != nil {
		h := s.status
		p.Head = fmt.Sprintf("%s, nestbox %s, Claude Code %s. %s", h.Host, h.Nestbox.Version, h.Claude.Version, p.Head)
	}
	p.Aspects = []aspect{judgeUse(p, s, now), judgeSpeed(p, s), judgeResources(p, s), judgeTests(p, s)}
	return p
}

// verdict turns what was found wrong into an aspect.
func verdict(id, name string, wrong []string, right string) aspect {
	if len(wrong) == 0 {
		return aspect{id, name, good, right}
	}
	return aspect{id, name, look, strings.Join(wrong, " ")}
}

func judgeUse(p *page, s *sources, now time.Time) aspect {
	p.Limits.Use = fmt.Sprintf("Good means: online at least %g%% of the time, no unplanned restart, no hook signal lost and no open event.", onlineLeast)
	if s.status == nil {
		return aspect{"use", "Use", unmeasured, "nestbox gave no answer."}
	}
	var wrong []string
	u := &p.Use
	byFolder := map[string][]folderState{}
	var names []string
	for _, st := range s.states {
		if byFolder[st.Folder] == nil {
			names = append(names, st.Folder)
		}
		byFolder[st.Folder] = append(byFolder[st.Folder], st)
	}
	slices.Sort(names)
	online, off := time.Duration(0), time.Duration(0)
	for _, n := range names {
		on, not := stretch(byFolder[n], s.from, now)
		online, off = online+on, off+not
		u.Folders = append(u.Folders, folderPart{n, daysOf(byFolder[n], s.from, now)})
	}
	right := "Nothing was lost."
	if online+off > 0 {
		share := math.Floor(1000*online.Seconds()/(online+off).Seconds()) / 10 // never 100 when some is missing
		note := fmt.Sprintf("%s not online in %s", spell(off), spell(online+off))
		if len(names) > 1 {
			note += fmt.Sprintf(", %d folders together", len(names))
		}
		u.Tiles = append(u.Tiles, tile{"Time online", trim(share) + "%", note})
		right = fmt.Sprintf("Online %s%% of the time, nothing lost.", trim(share))
		if share < onlineLeast {
			wrong = append(wrong, fmt.Sprintf("Online only %s%% of the time.", trim(share)))
		}
	}
	unplanned, all, first := 0, 0, ""
	for _, d := range s.history {
		if unplanned, all = unplanned+d.Unplanned, all+d.Restarts; first == "" || d.Day < first {
			first = d.Day
		}
	}
	if len(s.history) > 0 {
		u.Tiles = append(u.Tiles, tile{"Unplanned restarts", number(unplanned), number(all-unplanned) + " planned, both counted by whole days from " + first})
		if unplanned > 0 {
			wrong = append(wrong, count(unplanned, "unplanned restart")+".")
		}
	}
	if h := s.hooks; h != nil {
		note := number(h.Sent+h.Kept) + " taken"
		if h.Kept > 0 {
			note += fmt.Sprintf(", %d of them kept and read later", h.Kept)
			if h.NoAnswer > 0 {
				note += fmt.Sprintf(" (%d had no answer in time)", h.NoAnswer)
			}
		}
		if h.Refused > 0 {
			note += fmt.Sprintf("; %d refused, from a Claude Code that nestbox does not keep", h.Refused)
		}
		u.Tiles = append(u.Tiles, tile{"Hook signals lost", number(h.Lost), note})
		if h.Lost > 0 {
			wrong = append(wrong, count(h.Lost, "hook signal")+" lost.")
		}
	}
	if s.events != nil {
		open, recorded := 0, 0
		for _, e := range s.events {
			if e.State == "open" {
				open++
			}
			if !e.CreatedAt.Before(s.from) {
				recorded++
			}
		}
		u.Tiles = append(u.Tiles, tile{"Open events", number(open), number(recorded) + " new in this time"})
		if open > 0 {
			wrong = append(wrong, count(open, "event")+" open.")
		}
	}
	if len(wrong) == 0 && len(s.useGaps) > 0 {
		// Good is not said of a part that was not read.
		return aspect{"use", "Use", unmeasured, "Not read: " + strings.Join(s.useGaps, ", ") + ". Nothing is wrong in what was read."}
	}
	return verdict("use", "Use", wrong, right)
}

// notOnline are the states of a folder that should be online and is not.
var notOnline = []string{"starting", "down", "needs_action", "missing"}

// clip is the part of a state inside the time looked at.
func clip(st folderState, since, now time.Time) (from, to time.Time, ok bool) {
	from, to = st.Since, now
	if st.Until != nil {
		to = *st.Until
	}
	if from.Before(since) {
		from = since
	}
	return from, to, to.After(from)
}

// stretch adds up how long a folder was online, and not though it should.
func stretch(states []folderState, since, now time.Time) (online, off time.Duration) {
	for _, st := range states {
		from, to, ok := clip(st, since, now)
		switch {
		case !ok:
		case st.State == "online":
			online += to.Sub(from)
		case slices.Contains(notOnline, st.State):
			off += to.Sub(from)
		}
	}
	return online, off
}

// daysOf cuts a folder's states into the days of now's zone.
func daysOf(states []folderState, since, now time.Time) []dayPart {
	zone := now.Location()
	days := map[string]*dayPart{}
	for _, st := range states {
		from, to, ok := clip(st, since, now)
		if !ok || st.State != "online" && !slices.Contains(notOnline, st.State) {
			continue
		}
		for from, to = from.In(zone), to.In(zone); from.Before(to); {
			y, m, d := from.Date()
			start, end := time.Date(y, m, d, 0, 0, 0, 0, zone), time.Date(y, m, d+1, 0, 0, 0, 0, zone)
			stop := to
			if end.Before(stop) {
				stop = end
			}
			day := days[from.Format("2006-01-02")]
			if day == nil {
				day = &dayPart{Day: from.Format("2006-01-02")}
				days[day.Day] = day
			}
			long := end.Sub(start).Seconds()
			last := stop.Format("15:04")
			if stop.Equal(end) {
				last = "24:00"
			}
			text := fmt.Sprintf("%s to %s, %s", from.Format("15:04"), last, spell(stop.Sub(from)))
			if st.Reason != "" {
				text += ": " + strings.ReplaceAll(st.Reason, "_", " ")
			}
			day.Segments = append(day.Segments, segment{from.Sub(start).Seconds() / long, stop.Sub(start).Seconds() / long, st.State, text})
			switch took := stop.Sub(from).Seconds(); st.State {
			case "online":
				day.Online += took / 3600
			case "starting":
				day.Starting += took
			default:
				day.Down += took
			}
			from = stop
		}
	}
	out := make([]dayPart, 0, len(days))
	for _, d := range days {
		// The short ones last, so that they are drawn over the long ones.
		slices.SortStableFunc(d.Segments, func(a, b segment) int { return cmp.Compare(b.B-b.A, a.B-a.A) })
		out = append(out, *d)
	}
	slices.SortFunc(out, func(a, b dayPart) int { return strings.Compare(a.Day, b.Day) })
	return out
}

func judgeSpeed(p *page, s *sources) aspect {
	p.Limits.Speed = fmt.Sprintf("Good means: every hook under %g ms in 95 of 100 runs, and no case slower than the earlier version by 10%% and by 1 ms.", hookMost)
	sp := &p.Speed
	ops := slices.Clone(s.ops)
	slices.SortStableFunc(ops, func(a, b op) int { return cmp.Compare(b.High, a.High) })
	sp.Kinds = len(ops)
	for i, o := range ops {
		if i == slowestShown {
			break
		}
		sp.Requests = append(sp.Requests, []string{o.Name, number(o.Count), millis(o.Median), millis(o.High), millis(o.Max)})
	}
	if s.perf == nil || len(s.perf.Cases) == 0 {
		return aspect{"speed", "Speed", unmeasured, "The commands and hooks were not timed yet."}
	}
	sp.Against = s.perf.Old.Ref
	sp.Compared = fmt.Sprintf("Measured %s on %s at commit %s.", s.perf.MeasuredAt.Local().Format("2006-01-02 15:04"), system(s.perf.OS), s.perf.New.Commit)
	var wrong, slower []string
	least, most, longest := math.Inf(1), 0.0, 0.0
	for _, c := range s.perf.Cases {
		row := caseRow{Name: c.Name, Median: c.New.Median, High: c.New.High, Change: c.ChangePct, Runs: c.New.Runs, Slower: c.Verdict == "slower"}
		if c.Old != nil {
			row.OldMedian, row.OldHigh = &c.Old.Median, &c.Old.High
		}
		sp.Cases = append(sp.Cases, row)
		if row.Slower {
			slower = append(slower, c.Name)
		}
		if strings.HasPrefix(c.Name, "hook ") {
			least, most, longest = min(least, c.New.Median), max(most, c.New.Median), max(longest, c.New.High)
		}
	}
	slices.SortStableFunc(sp.Cases, func(a, b caseRow) int { return cmp.Compare(b.Median, a.Median) })
	if longest > hookMost {
		wrong = append(wrong, fmt.Sprintf("A hook takes %.0f ms in 5 of 100 runs.", longest))
	}
	if len(slower) > 0 {
		wrong = append(wrong, fmt.Sprintf("Slower than %s: %s.", sp.Against, strings.Join(slower, ", ")))
	}
	right := fmt.Sprintf("Nothing got noticeably slower since %s.", sp.Against)
	if most > 0 {
		took := fmt.Sprintf("%.0f", most)
		if low := fmt.Sprintf("%.0f", least); low != took {
			took = low + " to " + took
		}
		right = fmt.Sprintf("Hooks take %s ms. %s", took, right)
	}
	return verdict("speed", "Speed", wrong, right)
}

func judgeResources(p *page, s *sources) aspect {
	p.Limits.Resources = fmt.Sprintf("Good means: the warden and the keeper under %g MB together, the warden under %g%% of one core, and no memory that keeps growing.", memoryMost, processorMost)
	r := &p.Resources
	total := 0.0
	for _, d := range s.disk {
		r.Disk = append(r.Disk, bar{d.Name, d.MB, true})
		total += d.MB
	}
	slices.SortStableFunc(r.Disk, func(a, b bar) int { return cmp.Compare(b.MB, a.MB) })
	diskTile := tile{"Disk", megabytes(total), "the whole data location"}
	if s.status != nil {
		for _, f := range s.status.Folders {
			r.Memory = append(r.Memory, bar{"Claude Code: " + f.Folder, f.MemoryMB, false})
		}
	}
	if len(s.own) == 0 {
		if s.disk != nil {
			r.Tiles = append(r.Tiles, diskTile)
		}
		return aspect{"resources", "Resources", unmeasured, "This nestbox has not recorded its own memory and processor time yet."}
	}
	const mb = 1e6
	first, last := s.own[0], s.own[len(s.own)-1]
	r.Memory = append(r.Memory, bar{"nestbox warden", last.Warden / mb, true})
	if last.Keeper > 0 {
		r.Memory = append(r.Memory, bar{"nestbox keeper", last.Keeper / mb, true})
	}
	slices.SortStableFunc(r.Memory, func(a, b bar) int { return cmp.Compare(b.MB, a.MB) })
	span := last.T.Sub(first.T).Seconds()
	for i, o := range s.own {
		x := 1.0
		if span > 0 {
			x = o.T.Sub(first.T).Seconds() / span
		}
		r.Trend = append(r.Trend, trendRow{o.T.Local().Format("01-02 15:04"), x, o.Warden / mb, o.Keeper / mb,
			i > 0 && o.T.Sub(s.own[i-1].T) > recordsApart})
	}
	var wrong []string
	now := (last.Warden + last.Keeper) / mb
	r.Tiles = append(r.Tiles, tile{"Memory", megabytes(now), "the warden and the keeper, " + last.T.Local().Format("01-02 15:04")})
	if now > memoryMost {
		wrong = append(wrong, fmt.Sprintf("It takes %s of memory.", megabytes(now)))
	}
	right := megabytes(now) + " of memory"
	if share, ok := processor(s.own); ok {
		r.Tiles = append(r.Tiles, tile{"Processor", fmt.Sprintf("%.2f%%", share), "of one core, the warden, on average"})
		right += fmt.Sprintf(", %.2f%% of one core", share)
		if share > processorMost {
			wrong = append(wrong, fmt.Sprintf("The warden takes %.1f%% of one core.", share))
		}
	}
	if s.disk != nil {
		r.Tiles = append(r.Tiles, diskTile)
	}
	if a, b, ok := growth(s.own); ok && b > growthShare*a && b-a > growthLeast {
		wrong = append(wrong, fmt.Sprintf("The warden's memory grew from %s to %s.", megabytes(a), megabytes(b)))
	}
	return verdict("resources", "Resources", wrong, right+".")
}

// processor is the warden's share of one core between its records, in
// percent. A lower figure than the one before is another process's.
func processor(own []ownRecord) (float64, bool) {
	used, wall := 0.0, 0.0
	for i := 1; i < len(own); i++ {
		if took := own[i].CPU - own[i-1].CPU; own[i-1].CPU > 0 && took >= 0 {
			used, wall = used+took, wall+float64(own[i].T.Sub(own[i-1].T).Milliseconds())
		}
	}
	return 100 * used / max(wall, 1), wall > 0
}

// growth is the middle of the warden's memory in the first and the last day
// of the records, in MB; false when they do not cover enough days.
func growth(own []ownRecord) (first, last float64, ok bool) {
	day := 24 * time.Hour
	from, to := own[0].T, own[len(own)-1].T
	if to.Sub(from) < growthNeedDays*day {
		return 0, 0, false
	}
	middle := func(in func(ownRecord) bool) float64 {
		var v []float64
		for _, o := range own {
			if in(o) {
				v = append(v, o.Warden/1e6)
			}
		}
		slices.Sort(v)
		return v[len(v)/2]
	}
	return middle(func(o ownRecord) bool { return o.T.Before(from.Add(day)) }),
		middle(func(o ownRecord) bool { return o.T.After(to.Add(-day)) }), true
}

func judgeTests(p *page, s *sources) aspect {
	p.Limits.Tests = fmt.Sprintf("Good means: none failed, and no package, nor all of them together, at %g%% of the time budget or more.", budgetNear)
	var plain *testRun
	if s.tests != nil {
		for i := range s.tests.Runs {
			if s.tests.Runs[i].Kind == "plain" {
				plain = &s.tests.Runs[i]
			}
		}
	}
	if plain == nil {
		return aspect{"tests", "Tests", unmeasured, "The gate's results are not here."}
	}
	t := &p.Tests
	t.Ran = fmt.Sprintf("The gate's run of every test, %s on %s at commit %s", s.tests.MeasuredAt.Local().Format("2006-01-02 15:04"), system(s.tests.OS), s.tests.Commit)
	if s.tests.Changed {
		t.Ran += " with changes"
	}
	t.Ran += "."
	if !slices.ContainsFunc(s.tests.Runs, func(r testRun) bool { return r.Kind == "race" }) {
		t.Ran += " The tests with the race detector were left out."
	}
	var wrong []string
	names := map[string]string{"plain": "Unit and component tests", "race": "The same with the race detector", "integration": "Integration tests"}
	for _, r := range s.tests.Runs {
		note := "none failed"
		if r.Failed > 0 {
			note = count(r.Failed, "test") + " failed"
			wrong = append(wrong, fmt.Sprintf("%s: %s failed.", names[r.Kind], number(r.Failed)))
		}
		note += fmt.Sprintf(", %s skipped; %.0f s", number(r.Skipped), r.Seconds)
		if r.Budget > 0 {
			note += fmt.Sprintf(" of a budget of %.0f s", r.Budget)
			if 100*r.Seconds >= budgetNear*r.Budget {
				wrong = append(wrong, fmt.Sprintf("%s: %.0f s of a budget of %.0f s.", names[r.Kind], r.Seconds, r.Budget))
			}
		}
		t.Tiles = append(t.Tiles, tile{names[r.Kind], number(r.Passed) + " passed", note})
	}
	var near []string
	for _, k := range plain.Packages {
		if k.Budget > 0 {
			name := strings.TrimPrefix(k.Name, "nestbox/internal/")
			share := math.Round(100 * k.Seconds / k.Budget)
			t.Packages = append(t.Packages, packageRow{name, k.Seconds, k.Budget, share, share >= budgetNear})
		}
	}
	slices.SortStableFunc(t.Packages, func(a, b packageRow) int { return cmp.Compare(b.Share, a.Share) })
	for _, k := range t.Packages {
		if k.Near {
			near = append(near, fmt.Sprintf("%s %.0f%%", k.Name, k.Share))
		}
	}
	if len(t.Packages) > packagesShown {
		t.Packages = t.Packages[:packagesShown]
	}
	if len(near) > 0 {
		wrong = append(wrong, "Close to their time budget: "+strings.Join(near, ", ")+".")
	}
	return verdict("tests", "Tests", wrong, "All pass, within their time budgets.")
}
