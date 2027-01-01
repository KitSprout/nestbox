package textfmt

import (
	"strings"
	"unicode"

	"nestbox/internal/pattern"
)

var (
	plainWord  = pattern.Late(`^[\pL\pN\pM_@%+:,./-]+$`)
	notPlain   = pattern.Late(`[^\pL\pN\pM_@%+:,./-]`)
	homeInWord = "~/"
)

// ShellQuoted writes s in single quotes, as one word that a shell takes as it
// stands.
func ShellQuoted(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// ShellPath writes a path, or another word, as it is typed in a shell: what has a
// meaning there is escaped, and "~/" at its beginning stays the home folder.
func ShellPath(p string) string {
	head, rest := "", p
	if strings.HasPrefix(p, homeInWord) {
		head, rest = homeInWord, p[len(homeInWord):]
	}
	switch {
	case rest == "" && head != "" || plainWord().MatchString(rest):
		return p
	case rest == "" || strings.ContainsFunc(rest, unicode.IsControl): // no escape writes a line's end
		return head + ShellQuoted(rest)
	}
	return head + notPlain().ReplaceAllString(rest, `\$0`)
}
