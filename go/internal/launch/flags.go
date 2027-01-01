package launch

import (
	"slices"
	"strings"

	"nestbox/internal/claudecli"
)

// extraFlags drops the blacklisted and nestbox-owned options from a folder's
// extra flags.
func extraFlags(flags, blacklist []string) []string {
	return dropFlags(flags, func(name string) bool { return claudecli.IsOwnFlag(name) || slices.Contains(blacklist, name) })
}

// dropFlags drops the options that drop names. A dropped option written without
// "=" also takes the next argument when that does not start with "-": the service
// takes no positional arguments, so such an argument can only be the option's
// value.
func dropFlags(flags []string, drop func(name string) bool) []string {
	var out []string
	for i := 0; i < len(flags); i++ {
		name, _, inline := strings.Cut(flags[i], "=")
		if !drop(name) {
			out = append(out, flags[i])
			continue
		}
		if !inline && i+1 < len(flags) && !strings.HasPrefix(flags[i+1], "-") {
			i++
		}
	}
	return out
}
