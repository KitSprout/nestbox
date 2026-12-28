package textfmt

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ReadTime reads a time as nestbox's own commands take it: a duration back
// from now (3h, 7d, 2w), a date or a time in zone, nil being the host's, or
// RFC 3339.
func ReadTime(text string, now time.Time, zone *time.Location) (time.Time, error) {
	text = strings.TrimSpace(text)
	if d, err := time.ParseDuration(text); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	for unit, days := range map[string]int{"d": 1, "w": 7} {
		if n, err := strconv.Atoi(strings.TrimSuffix(text, unit)); err == nil && n >= 0 && strings.HasSuffix(text, unit) {
			return now.AddDate(0, 0, -n*days), nil
		}
	}
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t, nil
	}
	if zone == nil {
		zone = time.Local
	}
	for _, form := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(form, text, zone); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a time (2026-12-31 18:00) or a duration (3h, 7d)", text)
}
