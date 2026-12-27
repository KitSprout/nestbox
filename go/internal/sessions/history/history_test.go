package history

import (
	"errors"
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// probe is a module that holds a History over a stand-in Looker, which notes
// the tracked ids of each look and gives back what the test set.
type probe struct {
	h      *History
	tracks [][]string
	forget []string
	err    error
}

func (*probe) Name() string         { return "probe" }
func (*probe) Declare(d *decl.Decl) {}
func (p *probe) Start(c core.Core) error {
	p.h.Start(c)
	return nil
}

func (p *probe) Live() []Candidate { return nil }

func (p *probe) Left(_ *store.Tx, tracked []string, _ time.Time) ([]Candidate, []string, error) {
	p.tracks = append(p.tracks, slices.Sorted(slices.Values(tracked)))
	return nil, p.forget, p.err
}

func newProbe() *probe {
	p := &probe{}
	p.h = New(Config{
		Active: "active", Rows: 50, MaxRows: 500,
		On:        func() bool { return true },
		Interval:  func() time.Duration { return 10 * time.Minute },
		Retention: func() settings.Cap[time.Duration] { return settings.Cap[time.Duration]{Off: true} },
		Look:      func(time.Time) Looker { return p },
	})
	return p
}

// look advances the clock until the next look has been made.
func (p *probe) look(t *testing.T, h *coretest.Harness) {
	t.Helper()
	n := len(p.tracks)
	for i := 0; i < 24*60 && len(p.tracks) == n; i++ {
		h.Advance(time.Minute)
	}
	if len(p.tracks) == n {
		t.Fatal("no look was made")
	}
}

// The ids a look finds recorded no more are forgotten, also when the look
// then fails, and the next look is not asked about them.
func TestTheIdsALookForgetsAreNotTrackedAtTheNextLookWithOrWithoutAnError(t *testing.T) {
	t.Parallel()
	p := newProbe()
	h := coretest.New(t, coretest.Options{}, p)
	for _, id := range []string{"a", "b", "c"} {
		p.h.last[id] = Mark{State: "active"}
	}
	p.forget = []string{"a"}
	p.look(t, h)
	p.forget, p.err = []string{"b"}, errors.New("read failed")
	p.look(t, h)
	p.forget, p.err = nil, nil
	p.look(t, h)
	want := [][]string{{"a", "b", "c"}, {"b", "c"}, {"c"}}
	if !slices.EqualFunc(p.tracks, want, slices.Equal) {
		t.Fatalf("the looks were given %q, want %q", p.tracks, want)
	}
}
