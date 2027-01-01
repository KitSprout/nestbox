package textfmt

import "strings"

var breaks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n", "\v", "\n", "\f", "\n")

// Breaks is a text from outside with every kind of line break as the one of nestbox's own: what
// a terminal, a page or a model takes for the end of a line ends one here too.
func Breaks(s string) string { return breaks.Replace(s) }
