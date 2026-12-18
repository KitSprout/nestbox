package cli

import (
	"testing"
	"time"
)

func TestATimeLeftIsWrittenInItsLargestWholeUnitAndAsPastOnceGone(t *testing.T) {
	for d, want := range map[time.Duration]string{52*time.Minute + 30*time.Second: "52m", 4 * time.Minute: "4m",
		40 * time.Second: "40s", 61 * time.Minute: "1h", 0: "cold", -time.Minute: "cold"} {
		if got := leftUntil(d, "cold"); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}
