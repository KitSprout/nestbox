package extension

import (
	"testing"
	"time"
)

func TestAProgramThatTakesTooLongFailed(t *testing.T) {
	if got := outcome(Result{TimedOut: true, Code: 1}, nil, time.Minute); got.End != Fault || got.Reason != "it did not end within 1m0s" {
		t.Errorf("out of time: %+v", got)
	}
}
