package proc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clocktest"
)

// A run of lsof that hangs is ended, and the folder is not known.
func TestCwdDoesNotWaitForeverForLsof(t *testing.T) {
	dir := t.TempDir()
	lsof := filepath.Join(dir, "lsof")
	if err := os.WriteFile(lsof, []byte("#!/bin/sh\necho p1; echo n/wrong; exec sleep 300\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	clk := clocktest.New(time.Unix(0, 0))
	type answer struct {
		dir string
		err error
	}
	done := make(chan answer, 1)
	go func() { d, err := cwd(clk, lsof, 1); done <- answer{d, err} }()
	clk.BlockUntil(1)
	clk.Advance(lsofLimit)
	if a := clocktest.Receive(t, "the answer", done); a.dir != "" || a.err == nil || !strings.Contains(a.err.Error(), "no answer within 10s") {
		t.Errorf("%q, %v", a.dir, a.err)
	}
}
