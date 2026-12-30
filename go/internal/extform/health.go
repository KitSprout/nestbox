package extform

import (
	"fmt"
	"strings"
	"time"

	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// HealthRecheck is how old an answer of a health check is when a look has it run again,
// and the shortest interval at which it runs by itself.
//
//nestbox:fixed ext_health_recheck
const HealthRecheck = time.Minute

// healthLook is the word for a check that runs when somebody looks.
const healthLook = "look"

// HealthEveryText is when the health check runs as JSON has it: look, or such as 10m.
func HealthEveryText(every time.Duration) string {
	if every == 0 {
		return healthLook
	}
	return textfmt.Duration(every)
}

// HealthEveryShown is the same in words.
func HealthEveryShown(every time.Duration) string {
	if every == 0 {
		return "when it is looked at"
	}
	return "every " + textfmt.Span(every)
}

// ParseHealthEvery reads look or an interval.
func ParseHealthEvery(text string) (time.Duration, error) {
	if text = strings.TrimSpace(text); text == healthLook {
		return 0, nil
	}
	d, err := settings.ParseDuration(text)
	switch {
	case err != nil:
		return 0, fmt.Errorf("%q is neither look nor a duration, such as 10m or 1h", text)
	case d < HealthRecheck:
		return 0, fmt.Errorf("the shortest interval is %s", textfmt.Span(HealthRecheck))
	}
	return d, nil
}
