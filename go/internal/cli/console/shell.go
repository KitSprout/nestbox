package console

import (
	"path/filepath"
	"regexp"
	"strings"
)

// ShellWord writes a path so that a shell reads it back as one word.
func ShellWord(p string) string {
	if plainWord.MatchString(p) {
		return filepath.Clean(p)
	}
	return `"` + shellSpecial.ReplaceAllString(p, `\$0`) + `"`
}

// TypedPath is a folder the user typed as they can type it again: its ./
// stays, since a bare word is an extension's name.
func TypedPath(p string) string {
	if plainWord.MatchString(p) || strings.HasPrefix(p, "~") {
		return p
	}
	return ShellWord(p)
}

var (
	plainWord    = regexp.MustCompile(`^[\pL\pN_@%+:,./-]+$`)
	shellSpecial = regexp.MustCompile("[\"\\\\$`]")
)
