package clock_test

import (
	"testing"
	"time"

	"nestbox/internal/clock"
)

func TestOffsetTextWritesSecondsAsSignedHoursAndMinutes(t *testing.T) {
	for sec, want := range map[int]string{0: "+00:00", 28800: "+08:00", -12600: "-03:30", 19800: "+05:30"} {
		if got := clock.OffsetText(sec); got != want {
			t.Errorf("OffsetText(%d) = %q, want %q", sec, got, want)
		}
	}
}

func TestZoneNameIsTheTimeZoneVariableWhenSet(t *testing.T) {
	t.Setenv("TZ", "Asia/Taipei")
	if got := clock.ZoneName(time.Now()); got != "Asia/Taipei" {
		t.Fatalf("ZoneName = %q, want the TZ value", got)
	}
	t.Setenv("TZ", ":Europe/Berlin")
	if got := clock.ZoneName(time.Now()); got != "Europe/Berlin" {
		t.Fatalf("ZoneName = %q, want the TZ value without its leading colon", got)
	}
}
