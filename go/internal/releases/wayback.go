package releases

import (
	"fmt"
	"os"
	"path/filepath"
)

// VersionAt is the version whose program the link bin names; "" when it
// cannot be read.
func VersionAt(bin string) string {
	exe, err := os.Readlink(bin)
	if err != nil {
		return ""
	}
	return filepath.Base(filepath.Dir(exe))
}

// WayBack says how a host goes back to the version own from stored data that
// own does not read, written by the later version data. Only a later version
// has the command and puts the copy back, so it is said for the one that the
// link bin names, or else for the one to install again.
func WayBack(bin, own, data string) string {
	command := fmt.Sprintf("run 'nestbox install --version %s': ", own)
	if Compare(VersionAt(bin), own) > 0 {
		return "To go back, " + command + "the nestbox in place puts back the copy from before its update."
	}
	return "To go back, install nestbox " + data + " again and " + command + "it puts back the copy from before its update."
}
