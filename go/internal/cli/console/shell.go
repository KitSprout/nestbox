package console

import (
	"path/filepath"
	"strings"

	"nestbox/internal/pattern"
	"nestbox/internal/textfmt"
)

// ShellWord writes a path so that a shell reads it back as one word.
func ShellWord(p string) string {
	if plainWord().MatchString(p) {
		return filepath.Clean(p)
	}
	if strings.Contains(p, "!") { // a shell that is typed into looks for it in double quotes too
		return textfmt.ShellPath(p)
	}
	return `"` + shellSpecial().ReplaceAllString(p, `\$0`) + `"`
}

// TypedPath is a folder the user typed as they can type it again: its ./
// stays, since a bare word is an extension's name, and its ~ too, which
// nestbox reads as the home folder inside quotes as well.
func TypedPath(p string) string {
	if plainWord().MatchString(strings.TrimPrefix(p, "~")) || p == "~" {
		return p
	}
	return ShellWord(p)
}

var (
	plainWord    = pattern.Late(`^[\pL\pN_@%+:,./-]+$`)
	shellSpecial = pattern.Late("[\"\\\\$`]")
)
