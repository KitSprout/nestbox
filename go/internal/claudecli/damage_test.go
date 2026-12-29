//go:build !windows

package claudecli

import (
	"context"
	"errors"
	"nestbox/internal/coretest/progtest"
	"os"
	"path/filepath"
	"testing"
)

func TestAnExecutableWithABrokenHeaderIsDamaged(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	c.exe = filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(c.exe, make([]byte, 64), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Version(context.Background()); !errors.Is(err, ErrDamaged) || !errors.Is(err, ErrStart) {
		t.Fatalf("err = %v, want ErrDamaged and ErrStart", err)
	}
}

func TestAnExecutableKilledBySIGKILLIsDamaged(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	c.exe = filepath.Join(t.TempDir(), "claude")
	progtest.Script(t, c.exe, "kill -9 $$")
	if _, err := c.Version(context.Background()); !errors.Is(err, ErrDamaged) {
		t.Fatalf("err = %v, want ErrDamaged", err)
	}
}

func TestAnExecutableEndedByAnotherSignalIsNotDamaged(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	c.exe = filepath.Join(t.TempDir(), "claude")
	progtest.Script(t, c.exe, "kill -TERM $$")
	if _, err := c.Version(context.Background()); err == nil || errors.Is(err, ErrDamaged) {
		t.Fatalf("err = %v, want an error that is not ErrDamaged", err)
	}
}
