package switchlog

import (
	"errors"
	"strings"
	"syscall"
)

// noSpaceWords stand in the last line of standard error of a command that
// saves or converts the data when the disk was full: the driver, which can be
// of another version, knows that failure by them.
const noSpaceWords = "no space left on device"

// ErrorLine is the one line with which a command that saves or converts the
// data says why it failed.
func ErrorLine(err error) string {
	line := strings.ReplaceAll(err.Error(), "\n", "; ")
	low := strings.ToLower(line)
	full := errors.Is(err, syscall.ENOSPC) || strings.Contains(low, "disk is full") // the database's own words
	if full && !strings.Contains(low, noSpaceWords) {
		line += ": " + noSpaceWords
	}
	return line
}

// CodeOf is the code of a command that failed with last as the last line of
// its standard error.
func CodeOf(last string) string {
	if strings.Contains(strings.ToLower(last), noSpaceWords) {
		return CodeNoSpace
	}
	return CodeConvertFailed
}
