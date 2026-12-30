package extensions

import "slices"

// Clashes are the names of installed extensions that are among words, the first words
// of a nestbox's own commands.
func Clashes(names, words []string) []string {
	var out []string
	for _, w := range words {
		if slices.Contains(names, w) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return out
}
