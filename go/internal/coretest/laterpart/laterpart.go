// Package laterpart lets a test have an extension that asks for something which this version
// of nestbox reads and does not run yet, also while there is no such part of the contract.
package laterpart

import "nestbox/internal/manifest"

const name = "x-later"

// Field is the field of a manifest that asks for it, and Says why nothing of the extension is
// run then.
const (
	Field = `"` + name + `": true`
	Says  = "it asks for " + name + ", which this version of nestbox does not run yet"
)

func init() { manifest.StandIn = name }
