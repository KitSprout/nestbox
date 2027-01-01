package reports

import (
	"crypto/rand"
	"encoding/hex"
)

// newID is the id of a report: each one made has its own.
func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b) // it never fails
	return "rep-" + hex.EncodeToString(b)
}
