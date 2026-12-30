package reports_test

import (
	"os"
	"testing"
	"time"
)

// The reports at an interval go by the host's midnight, and the tests by nine o'clock UTC.
func TestMain(m *testing.M) {
	time.Local = time.UTC
	os.Exit(m.Run())
}
