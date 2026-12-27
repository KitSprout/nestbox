package switchlog

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"syscall"
	"testing"
)

// The driver knows a full disk by the words of the last line, whoever ran out
// of it.
func TestAFullDiskIsKnownByTheLastLine(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		err  error
		code string
	}{
		"a file":       {fmt.Errorf("saving: %w", &fs.PathError{Op: "write", Path: "/x", Err: syscall.ENOSPC}), CodeNoSpace},
		"the database": {errors.New("table events: database or disk is full (13)"), CodeNoSpace},
		"several":      {errors.Join(errors.New("one"), syscall.ENOSPC), CodeNoSpace},
		"another":      {errors.New("table events: no such column: state"), CodeConvertFailed},
	} {
		line := ErrorLine(c.err)
		if strings.Contains(line, "\n") || CodeOf(line) != c.code || strings.Count(line, noSpaceWords) > 1 {
			t.Errorf("%s: %q has the code %s", name, line, CodeOf(line))
		}
	}
}
