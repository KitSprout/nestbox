package brought

import (
	"errors"
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/extform"
)

func TestTheRowsAreSaidAsTheyComeUntilAllWereGoneThrough(t *testing.T) {
	feeds, notes := extform.Brought{Name: "feeds", Runs: true, Text: "feeds runs."}, extform.Brought{Name: "notes", Text: "notes stays."}
	none := extform.AfterSwitch{Switch: "sw-1"}
	of := func(over bool, rows ...extform.Brought) extform.AfterSwitch {
		return extform.AfterSwitch{Switch: "sw-1", Over: over, Rows: rows}
	}
	const notSaid = "nestbox does not say what became of the extensions that rest; 'nestbox extensions' shows how they stand."
	const updating = "Updating the extensions that rest: feeds, notes."
	for name, c := range map[string]struct {
		answer func(at time.Duration) (extform.AfterSwitch, *api.Error)
		stop   time.Duration // the user ends the wait
		said   []string
		rows   int
		took   [2]time.Duration
	}{
		"at once": {func(time.Duration) (extform.AfterSwitch, *api.Error) { return of(true, feeds, notes), nil }, 0, []string{"feeds runs.", "notes stays."}, 2, [2]time.Duration{0, 0}},
		"one after the other": {func(at time.Duration) (extform.AfterSwitch, *api.Error) {
			switch {
			case at < 8*time.Second:
				return none, nil
			case at < 20*time.Second:
				return of(false, feeds), nil
			}
			return of(true, feeds, notes), nil
		}, 0, []string{updating, "feeds runs.", "notes stays."}, 2, [2]time.Duration{20 * time.Second, 22 * time.Second}},
		"a nestbox that begins anew": {func(at time.Duration) (extform.AfterSwitch, *api.Error) {
			switch {
			case at < 2*time.Second:
				return of(false, feeds), nil
			case at < 4*time.Second:
				return of(false), nil
			}
			return of(true, feeds, notes), nil
		}, 0, []string{"feeds runs.", "notes stays."}, 2, [2]time.Duration{4 * time.Second, 5 * time.Second}},
		"a nestbox that was away": {func(at time.Duration) (extform.AfterSwitch, *api.Error) {
			if at < 30*time.Second {
				return none, &api.Error{Code: api.CodeStarting}
			}
			return of(true, feeds), nil
		}, 0, []string{updating, "feeds runs."}, 1, [2]time.Duration{30 * time.Second, 32 * time.Second}},
		"a nestbox of before": {func(time.Duration) (extform.AfterSwitch, *api.Error) {
			return none, &api.Error{Code: api.CodeUnknownOp}
		}, 0, nil, 0, [2]time.Duration{0, 0}},
		"it does not know of the switch": {func(time.Duration) (extform.AfterSwitch, *api.Error) {
			return extform.AfterSwitch{Switch: "sw-0", Over: true, Rows: []extform.Brought{feeds}}, nil
		}, 0,
			[]string{updating, notSaid}, 0, [2]time.Duration{10 * time.Second, 12 * time.Second}},
		"it stays away": {func(time.Duration) (extform.AfterSwitch, *api.Error) { return none, &api.Error{Code: api.CodeStarting} }, 0,
			[]string{updating, notSaid}, 0, [2]time.Duration{time.Minute, 62 * time.Second}},
		"it takes for ever": {func(time.Duration) (extform.AfterSwitch, *api.Error) { return none, nil }, 0, []string{updating, goesOn}, 0, [2]time.Duration{30 * time.Minute, 31 * time.Minute}},
		"the user ends it":  {func(time.Duration) (extform.AfterSwitch, *api.Error) { return of(false, feeds), nil }, 3 * time.Second, []string{"feeds runs.", goesOn}, 1, [2]time.Duration{3 * time.Second, 4 * time.Second}},
	} {
		clk := clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
		began := clk.Now()
		var said []string
		f := Follow{Clock: clk, Switch: "sw-1", Say: func(l string) { said = append(said, l) },
			Ask: func() (api.Response, error) {
				a, e := c.answer(clk.Now().Sub(began))
				if e != nil && e.Code == api.CodeStarting {
					return api.Response{}, errors.New("no answer")
				} else if e != nil {
					return api.Fail(e), nil
				}
				return api.Reply(a)
			},
			Pause: func(d time.Duration) bool {
				clk.Advance(d)
				return c.stop == 0 || clk.Now().Sub(began) < c.stop
			}}
		rows := f.Rows([]string{"feeds", "notes"})
		if took := clk.Now().Sub(began); !slices.Equal(said, c.said) || len(rows) != c.rows || took < c.took[0] || took > c.took[1] {
			t.Errorf("%s: %d rows after %s, said %q", name, len(rows), took, said)
		}
	}
	if rows := (Follow{}).Rows(nil); rows != nil {
		t.Errorf("without an extension that rests: %v", rows)
	}
}
