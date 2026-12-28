package fakeclaude

import (
	"encoding/json"
	"os"
	"testing"
)

// A control file names the test that wrote it.
func TestAControlFileNamesTheProcessOfItsTest(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(Control{Version: "1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	var c Control
	if err := json.Unmarshal(b, &c); err != nil || c.Version != "1.2.3" || c.Test == nil || c.Test.PID != os.Getpid() {
		t.Fatalf("read back: %+v (%v) from %s", c, err, b)
	}
}
