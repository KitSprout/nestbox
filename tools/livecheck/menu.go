package main

import (
	"fmt"
	"regexp"
	"strings"
)

// A menu of the program is answered by what it shows: each choice names a row by its
// label, and the marker is moved, one key at a time, until it stands there. A row more or
// less, or another order, changes nothing.

// choice is one key pressed on one row of a menu.
type choice struct {
	row string // its label; "" is the row on which the marker stands
	key string
}

const (
	keyUp, keyDown = "\x1b[A", "\x1b[B"
	keyEnter       = "\r"
	keySpace       = " "
	keyEsc         = "\x1b"
)

// keyNames are the keys as the capture and the plan write them.
var keyNames = map[string]string{keyEnter: "Enter", keySpace: "Space"}

func (c choice) String() string {
	if c.row == "" {
		return keyNames[c.key]
	}
	return keyNames[c.key] + " on " + c.row
}

// choices is the list as the capture and the plan write it.
func choices(list []choice) string {
	var out []string
	for _, c := range list {
		out = append(out, c.String())
	}
	return strings.Join(out, ", ")
}

// maxMoves is how often the marker is moved for one choice at most.
const maxMoves = 60

// chooser makes the choices of one command's menu.
type chooser struct {
	left  []choice
	moves int
}

// next takes what the terminal has shown since the last key and gives the key to press, ""
// while the menu is not drawn whole or no choice is left. A choice that cannot be made
// gives why, with the key that leaves the menu.
func (c *chooser) next(shown string) (key, problem string) {
	if len(c.left) == 0 {
		return "", ""
	}
	m, ok := lastMenu(shown)
	if !ok {
		return "", ""
	}
	want := c.left[0]
	to := m.on
	if want.row != "" {
		if to = m.find(want.row); to < 0 {
			return c.stop(fmt.Sprintf("its menu has no row %q", want.row), m)
		}
	}
	switch {
	case m.on < 0:
		return c.stop("no row of its menu is marked", m)
	case to == m.on:
		c.left, c.moves = c.left[1:], 0
		return want.key, ""
	case c.moves == maxMoves:
		return c.stop(fmt.Sprintf("the marker does not come to the row %q", want.row), m)
	}
	c.moves++
	if to < m.on {
		return keyUp, ""
	}
	return keyDown, ""
}

func (c *chooser) stop(why string, m menu) (key, problem string) {
	c.left = nil
	return keyEsc, why + "; it shows: " + strings.Join(m.lines, " | ")
}

// menu is a menu as it stands on the terminal.
type menu struct {
	lines []string // without what marks and ticks a row
	on    int      // the line with the marker, -1 for none
}

const (
	// redraw begins each drawing of a menu, in the place of the one before.
	redraw = "\r\x1b[J"
	marker = "❯ "
)

var (
	menuHint = regexp.MustCompile(`· Esc \S+$`) // the last line of every menu
	tickBox  = regexp.MustCompile(`^\[[ x]\] `)
)

// lastMenu is the menu drawn last in text; false while it is not there whole.
func lastMenu(text string) (menu, bool) {
	at := strings.LastIndex(text, redraw)
	if at < 0 {
		return menu{}, false
	}
	text = strings.ReplaceAll(stripEscapes(text[at+len(redraw):]), "\r", "")
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if !strings.HasSuffix(text, "\n") || !menuHint.MatchString(lines[len(lines)-1]) {
		return menu{}, false
	}
	m := menu{on: -1}
	for i, l := range lines {
		if rest, on := strings.CutPrefix(l, marker); on {
			l, m.on = rest, i
		}
		m.lines = append(m.lines, tickBox.ReplaceAllString(strings.TrimSpace(l), ""))
	}
	return m, true
}

// find is the line of the row with the label, whose value stands two spaces or more behind
// it; -1 for none.
func (m menu) find(label string) int {
	for i, l := range m.lines {
		if rest, ok := strings.CutPrefix(l, label); ok && (rest == "" || strings.HasPrefix(rest, "  ")) {
			return i
		}
	}
	return -1
}
