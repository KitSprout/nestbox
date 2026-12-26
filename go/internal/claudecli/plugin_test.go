package claudecli

import (
	"context"
	"strings"
	"testing"
)

// A plugin command that ends with 0 is done; any other code is an error that
// names the command, the code and Claude Code's own first line.
func TestAPluginCommandFailsWithItsExitCodeAndFirstLine(t *testing.T) {
	ok := newTestCLI(t, fakeControl{})
	if err := ok.Plugin(context.Background(), "install", "nestbox@nestbox-local"); err != nil {
		t.Fatal(err)
	}
	bad := newTestCLI(t, fakeControl{PluginExit: 1, PluginError: "Marketplace not found"})
	err := bad.Plugin(context.Background(), "install", "nestbox@nestbox-local")
	if err == nil || !strings.Contains(err.Error(), "claude plugin install nestbox@nestbox-local exited 1: Marketplace not found") {
		t.Fatalf("%v", err)
	}
}
