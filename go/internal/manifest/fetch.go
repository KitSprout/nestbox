package manifest

import (
	"time"

	"nestbox/internal/schedule"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// Limit is how long one run may take.
func (f Fetch) Limit() time.Duration { return itemLimit(f.Timeout) }

// Proposed is the choice of an extension added without changing it.
func (f Fetch) Proposed() FetchChoice { return FetchChoice{On: true, Every: f.Timing.Every} }

// At is the schedule of the runs at the interval that the user chose. Whether one that was
// missed is made up for is the manifest's to say.
func (f Fetch) At(every time.Duration) schedule.Schedule {
	return schedule.Schedule{Every: every, CatchUp: f.Timing.CatchUp}
}

// FetchChoice is what the user chose for the runs that look for messages.
type FetchChoice struct {
	On    bool          `json:"on"`
	Every time.Duration `json:"every"` // the interval, kept while it is off
}

// EveryText is the interval as JSON gives it, such as 30m.
func (c FetchChoice) EveryText() string { return textfmt.Duration(c.Every) }

// FetchAt is the choice as it is kept.
func FetchAt(on bool, every string) (FetchChoice, error) {
	d, err := settings.ParseDuration(every)
	return FetchChoice{On: on, Every: d}, err
}
