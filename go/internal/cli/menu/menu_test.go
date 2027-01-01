package menu

import (
	"io"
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

func TestTickingANameThatIsTyped(t *testing.T) {
	typed := []string{"kim", "docs"}
	m, drawn := on("\x1b[F\r\x1b[F\r\r", 0)
	is, all, ok := m.TickOf(Ticking{Title: "From", Names: []string{"docs", "web"}, Ticked: []int{1}, Other: "Another address",
		Type: func() (string, bool) { n := typed[0]; typed = typed[1:]; return n, true }})
	// One that is there already is ticked and stands once.
	if !ok || !reflect.DeepEqual(is, []int{0, 1, 2}) || !reflect.DeepEqual(all, []string{"docs", "web", "kim"}) {
		t.Errorf("%v %v %v\n%s", is, all, ok, drawn())
	}
	m, _ = onKeys("\x1b[F\r\x1b", 60, 0)
	if _, _, ok := m.TickOf(Ticking{Names: []string{"docs"}, Other: "Another", Type: func() (string, bool) { return "", false }}); ok {
		t.Error("Esc took it")
	}
}

func order(rows ...string) Order {
	o := Order{Title: "The list", More: []Entry{{Label: "Add"}}}
	for _, r := range rows {
		o.Rows = append(o.Rows, Entry{Label: r, Tail: " · tail", Notes: []string{"About " + r + "."}})
	}
	return o
}

func TestARowOfAListIsCarriedOpenedAndTakenOut(t *testing.T) {
	const up, down, end = "\x1b[A", "\x1b[B", "\x1b[F"
	for name, c := range map[string]struct {
		keys string
		did  Did
		left bool
	}{
		"opened":                         {down + "\r", Did{What: Opened, At: 1}, false},
		"the row below the list":         {end + "\r", Did{What: Opened, At: 3}, false},
		"the same by Space":              {end + " ", Did{What: Opened, At: 3}, false},
		"taken out":                      {down + "x", Did{What: Taken, At: 1}, false},
		"no row to take out":             {end + "x" + up + "x", Did{What: Taken, At: 2}, false},
		"carried down":                   {" " + down + " ", Did{Carried, 0, 1}, false},
		"carried up over the end":        {" " + up + "\r", Did{Carried, 0, 2}, false},
		"put down where it was":          {" " + down + up + " x", Did{What: Taken, At: 0}, false},
		"put back":                       {" " + down + down + "\x1b\r", Did{What: Opened, At: 0}, false},
		"left":                           {down + "\x1b", Did{}, true},
		"Ctrl+C while a row is carried":  {" " + down + "\x03", Did{}, true},
		"another key does nothing to it": {"qz\r", Did{What: Opened, At: 0}, false},
	} {
		var w Place
		// Each key comes by itself, as a terminal gives them.
		m, drawn := onKeys(c.keys, 60, 0)
		if did, ok := m.Order(order("one", "two", "three"), &w); did != c.did || ok == c.left {
			t.Errorf("%s: %+v %v\n%s", name, did, ok, drawn())
		}
	}
}

func TestACarriedRowIsShownWhereItIsPutDown(t *testing.T) {
	m, drawn := onKeys(" \x1b[B", 60, 0)
	m.Order(order("one", "two"), &Place{})
	out := drawn()
	out = out[strings.LastIndex(out, "The list"):]
	for _, want := range []string{"  1  two · tail", "❯ 2  one · tail", "Row 1 moves to place 2.", "↑↓ move the row · Space put it here · Esc put it back"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

func TestALongListScrollsAndALongRowKeepsItsEnd(t *testing.T) {
	var rows []string
	for c := 'a'; c <= 'z'; c++ {
		rows = append(rows, "Messages of a sender with a long name in the row "+string(c))
	}
	o := order(rows...)
	o.Rows[13].Under = []string{"Never decides: row 2 takes its messages."}
	m, drawn := onKeys("\x1b[6~\x1b[B\x1b[B\x1b[B", 60, 20)
	w := Place{}
	m.Order(o, &w)
	out := drawn()
	out = out[strings.LastIndex(out, "The list"):]
	for _, want := range []string{"❯ 14  Messages of a sender", "... · tail\n", "     Never decides: row 2 takes its messages.", "↑ ", "↓ ", "row n.\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		if n := textfmt.DisplayWidth(l); n > 60 {
			t.Errorf("%d columns: %s", n, l)
		}
	}
	if n := strings.Count(out, "\n"); n > 20 {
		t.Errorf("%d lines in a window of 20", n)
	}
}

// one gives one key at each read.
type one []string

func (k *one) Read(p []byte) (int, error) {
	if len(*k) == 0 {
		return 0, io.EOF
	}
	n := copy(p, (*k)[0])
	*k = (*k)[1:]
	return n, nil
}

func onKeys(keys string, columns, rows int) (*Menu, func() string) {
	var b strings.Builder
	s := textfmt.NewScreen(&b, columns)
	s.Size = func() (int, int) { return columns, rows }
	k := one(regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z~]|(?s:.)`).FindAllString(keys, -1))
	return New(&k, s), func() string {
		return strings.ReplaceAll(regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(b.String(), ""), "\r\n", "\n")
	}
}
