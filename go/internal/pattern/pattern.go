// Package pattern has regular expressions that are compiled when they are first used. Every
// hook and every command is a process of its own, which uses few of them, and one with
// classes of letters or a counted repeat takes longer to compile than all else that the
// process does before its work.
package pattern

import (
	"regexp"
	"sync"
)

// Late is the regular expression of text, which has to be valid: compiled at the first call.
func Late(text string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(text) })
}
