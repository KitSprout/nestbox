package changes

import (
	"nestbox/internal/extform"
)

// HeldSecrets are the secret settings of the extension that have a value, by their keys.
func HeldSecrets(x *extform.Installed) []string {
	var out []string
	if x.Manifest != nil {
		for _, s := range x.Manifest.Settings {
			if _, ok := x.Value(s); ok && s.Secret {
				out = append(out, s.Key)
			}
		}
	}
	return out
}
