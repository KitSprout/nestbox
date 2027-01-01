package form

import (
	"regexp"
	"strings"
	"unicode"

	"nestbox/internal/pattern"
)

// readMost is how much of a text from outside is looked at.
const readMost = 600

// links are what an app makes a link or a picture of: the text of one that has a text
// stays.
var links = []struct {
	is func() *regexp.Regexp
	to string
}{
	{pattern.Late(`!?\[([^\[\]]*)\]\([^()]*(?:\([^()]*\)[^()]*)*\)`), "$1"},
	{pattern.Late(`(?i)<?[a-z0-9+.-]*://[^\s<>]*>?`), ""},
	{pattern.Late(`(?i)(^|[^\pL\pN])(?:www\.|mailto:)[^\s<>]+>?`), "$1"},
	{pattern.Late(`<?[^\s<>()\[\],;:]+@[^\s<>()\[\],;:]+\.[^\s<>()\[\],;:]+>?`), ""},
}

// leftTarget is the target of a link whose text the first of links does not take.
var leftTarget = pattern.Late(`\]\(\s*\S*`)

// linkPasses is how often links are looked for: what is taken out can leave another one.
// What is still there then loses what makes it a link.
const linkPasses = 4

// Outside is a text of somebody else's in one line, without what moves or turns what
// stands beside it, and without links.
func Outside(s string) string {
	if r := []rune(s[:min(len(s), 4*readMost)]); len(r) > readMost {
		s = string(r[:readMost])
	}
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), r == '\u2028', r == '\u2029':
			return ' '
		case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.Co), r == unicode.ReplacementChar:
			return -1 // marks of direction and characters without a width are among them
		}
		return r
	}, s)
	for range linkPasses {
		was := s
		for _, l := range links {
			s = l.is().ReplaceAllString(s, l.to)
		}
		if s = leftTarget().ReplaceAllString(s, "]"); s == was {
			return OneLine(s)
		}
	}
	return OneLine(strings.NewReplacer("](", "] (", "://", " ", "www.", "www ", "@", " ").Replace(s))
}
