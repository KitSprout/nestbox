package api

import (
	"strings"
	"unicode"
)

// IsYes reads the answer typed to a yes/no question whose default is no:
// "y" or "yes", full-width characters read as ASCII, invisible format
// characters removed, spaces trimmed and case ignored. Any other answer is
// no.
func IsYes(s string) bool {
	var b strings.Builder
	for _, r := range s {
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		if r == 0x3000 {
			r = ' '
		}
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	a := strings.TrimSpace(b.String())
	return a == "y" || a == "yes"
}
