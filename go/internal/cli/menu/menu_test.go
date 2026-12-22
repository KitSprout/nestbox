package menu

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"nestbox/internal/textfmt"
)

// on is a menu that reads the keys, in a window of rows lines, and what it
// has drawn, without styles.
func on(keys string, rows int) (*Menu, func() string) {
	var b strings.Builder
	s := textfmt.NewScreen(&b, 60)
	s.Size = func() (int, int) { return 60, rows }
	return New(strings.NewReader(keys), s), func() string {
		return strings.ReplaceAll(regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(b.String(), ""), "\r\n", "\n")
	}
}

func TestKeysAreNamedWhicheverWayATerminalSendsThem(t *testing.T) {
	m, _ := on("\x1b[A\x1bOB\x1b[5~\x1b[6~\x1b[H\x1bOF\x1b[1~\x1b[4~\x1b[3~\ta \x7f\rµ\x1b[1;5A\x1b", 0)
	want := []string{Up, Down, PageUp, PageDown, Home, End, Home, End, "", Down, "a", Space, Back, Enter, "µ", Up, Esc}
	for i, w := range want {
		if got := m.Key(); got != w {
			t.Errorf("key %d is %q, not %q", i, got, w)
		}
	}
	if m.Stopped() {
		t.Error("stopped before the keys ended")
	}
	if m.Key() != Esc || !m.Stopped() || m.Key() != Esc {
		t.Error("the end of the keys does not stop the menu")
	}
}

func TestCtrlCStopsTheMenuForGood(t *testing.T) {
	m, _ := on("\x03a", 0)
	if m.Key() != Esc || !m.Stopped() || m.Key() != Esc {
		t.Error("not stopped")
	}
}

func TestMovingWrapsAtTheEndsByOneAndStopsThereByAPage(t *testing.T) {
	for _, c := range []struct {
		key     string
		cur, to int
	}{{Up, 0, 29}, {Down, 29, 0}, {Down, 3, 4}, {PageDown, 3, 13}, {PageDown, 25, 29}, {PageUp, 5, 0}, {Home, 9, 0}, {End, 9, 29}} {
		if got, ok := Move(c.key, c.cur, 30); got != c.to || !ok {
			t.Errorf("%s at %d goes to %d, not %d", c.key, c.cur, got, c.to)
		}
	}
	if got, ok := Move("x", 4, 30); got != 4 || ok {
		t.Errorf("another key moves to %d", got)
	}
}

func TestPickingFromMoreThanTheWindowHolds(t *testing.T) {
	var items []string
	for c := 'a'; c <= 'z'; c++ {
		items = append(items, "item "+string(c))
	}
	m, drawn := on("\x1b[F\r", 12)
	i, ok := m.Pick("Which?", "One of them.", items, 0)
	if !ok || i != 25 {
		t.Errorf("%d %v", i, ok)
	}
	if out := drawn(); !strings.Contains(out, "❯ item z") || !strings.Contains(out, "↑ ") || !strings.Contains(out, "  One of them.\n") {
		t.Errorf("%s", out)
	}
	m, _ = on("\x1b", 12)
	if _, ok := m.Pick("Which?", "", items, 3); ok {
		t.Error("Esc chose")
	}
}

func TestTicking(t *testing.T) {
	names := []string{"direct", "messages", "events"}
	m, _ := on(" \x1b[B \r", 0)
	if got, ok := m.Tick("What?", "", names, []string{"direct"}, ""); !ok || !reflect.DeepEqual(got, []string{"messages"}) {
		t.Errorf("%v %v", got, ok)
	}
	m, _ = on(" \r", 0)
	if got, ok := m.Tick("What?", "", names, []string{"direct"}, ""); !ok || len(got) != 0 {
		t.Errorf("none: %v %v", got, ok)
	}
	m, drawn := on(" \r \r", 0)
	if got, ok := m.Tick("What?", "", names, []string{"direct"}, "Tick one first."); !ok || len(got) != 1 || !strings.Contains(drawn(), "Tick one first.") {
		t.Errorf("at least one: %v %v", got, ok)
	}
}

func TestTypingUntilItFits(t *testing.T) {
	m, drawn := on("\x7f9 x\r\x7f\x7f\r", 0)
	got, ok := m.Type(Typing{Title: "Port", Text: "80", Hint: "Enter done", About: "Where it listens.", Check: func(s string) string {
		if strings.Contains(s, "x") {
			return "Write a number."
		}
		return ""
	}})
	if !ok || got != "89" {
		t.Errorf("%q %v", got, ok)
	}
	if out := drawn(); !strings.Contains(out, "Write a number.") || !strings.Contains(out, "❯ 89 x▏") || !strings.Contains(out, "Where it listens.") {
		t.Errorf("%s", out)
	}
	m, drawn = on("pw\r", 0)
	if got, _ := m.Type(Typing{Title: "Token", Secret: true}); got != "pw" || strings.Contains(drawn(), "pw") {
		t.Errorf("a secret: %q\n%s", got, drawn())
	}
}
