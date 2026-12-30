package launch_test

import (
	"os"
	"testing"

	"nestbox/internal/fakeclaude"
)

func TestMain(m *testing.M) {
	fakeclaude.RunIfAsked()
	os.Exit(m.Run())
}
