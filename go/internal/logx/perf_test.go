package logx

import (
	"testing"
	"time"
)

func TestPercentileIsTheNearestRank(t *testing.T) {
	d := []time.Duration{1, 2, 3, 4}
	if percentile(d, 50) != 2 || percentile(d, 95) != 4 || percentile(d, 25) != 1 || percentile(d[:1], 99) != 1 {
		t.Error("percentile")
	}
}
