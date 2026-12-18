package clock

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// OffsetText writes a zone's offset in seconds east of UTC as +hh:mm.
func OffsetText(sec int) string {
	sign := '+'
	if sec < 0 {
		sign, sec = '-', -sec
	}
	return fmt.Sprintf("%c%02d:%02d", sign, sec/3600, sec%3600/60)
}

// ZoneName is the host's time zone as its settings name it: the TZ
// variable, else the zone the system's local-time link points to, else the
// abbreviation of now's zone.
func ZoneName(now time.Time) string {
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); tz != "" {
		return tz
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(target, "zoneinfo/"); ok && name != "" {
			return name
		}
	}
	abbr, _ := now.Zone()
	return abbr
}
