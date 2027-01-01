package extform

import (
	"strings"
	"time"

	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// Fetched is how far the runs are that look for messages, as the row of the extension keeps
// it. Its times are the calendar's.
type Fetched struct {
	// Since is the start of the last run that was taken: the next is to find what came
	// from then on.
	Since time.Time `json:"since,omitzero"`
	// Taken is when that one was through.
	Taken time.Time `json:"taken,omitzero"`
	// Due is the last occurrence done, or from when the interval counts, which is Every; ""
	// while the runs are off. While Due is zero the first run is still to come, at once.
	Due   time.Time `json:"due,omitzero"`
	Every string    `json:"every,omitempty"`
	// Began is the start of the run under way, whose messages are not all written.
	Began time.Time `json:"began,omitzero"`
	// Reason is why the last run was not taken, Refused what of the last one that was taken
	// was refused for good; one of them at most is there.
	Reason  string `json:"reason,omitempty"`
	Refused string `json:"refused,omitempty"`
}

// FetchNote is how far the runs are that look for messages, for whoever shows it.
type FetchNote struct {
	TakenAt *time.Time // when the last one was taken; nil: none was
	NextAt  *time.Time // when the next one is due
	// Reason is why the last one was not taken, Refused what of it was refused.
	Reason, Refused string
}

// FetchNow is how far they are; nothing while they are off.
func (x *Installed) FetchNow() FetchNote {
	if x.Record.Fetch == nil || !x.Record.Fetch.On {
		return FetchNote{}
	}
	return x.Stand.Fetch
}

// Said is what was wrong with the last run; "" when nothing was.
func (n FetchNote) Said() string {
	if n.Refused != "" {
		return "refused: " + n.Refused
	}
	return n.Reason
}

// NotFetched says what was wrong with the last run that looked for messages; "" when
// nothing was.
func (x *Installed) NotFetched() string {
	n := x.FetchNow()
	switch {
	case n.Refused != "":
		return "a message that it found was refused: " + n.Refused
	case n.Reason == "":
		return ""
	}
	why := "looking for messages failed: " + n.Reason
	if n.NextAt != nil {
		why += "; it looks again at " + textfmt.Time(*n.NextAt, nil)
	}
	return why
}

// FetchShown is when an extension looks for messages.
func FetchShown(c manifest.FetchChoice) string {
	if !c.On {
		return "no"
	}
	return "every " + textfmt.Span(c.Every)
}

// FetchText is what the user agrees to with it.
func FetchText(every time.Duration) string {
	return strings.ReplaceAll(manifest.FetchCapability.Permission[0], "{every}", textfmt.Span(every))
}
