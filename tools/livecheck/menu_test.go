package main

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// standInMenu draws a menu as the program does and moves its marker by the keys.
type standInMenu struct {
	title string
	rows  []string
	at    int
	drawn int
}

func (m *standInMenu) draw() string {
	out := "\x1b[?25l"
	if m.drawn > 0 {
		out += "\x1b[" + string(rune('0'+m.drawn%10)) + "A"
	}
	out += redraw + "\x1b[1m" + m.title + "\x1b[22m\r\n\r\n"
	for i, r := range m.rows {
		mark := "  "
		if i == m.at {
			mark = "\x1b[36m" + marker + "\x1b[39m"
		}
		out += mark + r + "\r\n"
	}
	m.drawn = len(m.rows) + 3
	return out + "\r\n\x1b[2m↑↓ move · Enter change or choose · Esc cancel\x1b[22m\r\n"
}

func (m *standInMenu) press(key string) {
	switch key {
	case keyUp:
		m.at--
	case keyDown:
		m.at++
	}
}

// The marker is moved to the row that has the label, wherever that stands.
func TestARowIsChosenByItsLabel(t *testing.T) {
	for name, rows := range map[string][]string{
		"as it is":       {"Sends messages to          work", "Message delivery           Next turn", "Its messages are           information only", "Add livecheck", "Cancel"},
		"a row more":     {"Sends messages to          work", "Message delivery           Next turn", "Session                    The one it is for", "Its messages are  x", "Add livecheck", "Cancel"},
		"another order":  {"Add livecheck", "Cancel", "Message delivery           Next turn"},
		"a longer label": {"Message delivery of others  no", "Add livecheck now", "Message delivery  Manual", "Add livecheck"},
	} {
		m := &standInMenu{title: "Add livecheck?", rows: rows, at: len(rows) - 1}
		c := &chooser{left: []choice{{"Message delivery", keyEnter}, {"Add livecheck", keyEnter}}}
		var chosen []string
		for n := 0; len(c.left) > 0; n++ {
			key, problem := c.next(m.draw())
			if problem != "" || n > 20 {
				t.Fatalf("%s: %s after %d keys", name, problem, n)
			}
			if key == keyEnter {
				chosen = append(chosen, strings.TrimSpace(strings.Split(rows[m.at], "  ")[0]))
			}
			m.press(key)
		}
		if !slices.Equal(chosen, []string{"Message delivery", "Add livecheck"}) {
			t.Errorf("%s: chose %q", name, chosen)
		}
		if key, problem := c.next(m.draw()); key != "" || problem != "" {
			t.Errorf("%s: a key after the last choice: %q %s", name, key, problem)
		}
	}
}

// Ticked or not, a row is found by its name; "" is the one that is marked.
func TestATickedRowAndTheMarkedOne(t *testing.T) {
	m := &standInMenu{title: "Which folders?", rows: []string{"[x] entry", "[ ] work"}}
	c := &chooser{left: []choice{{"work", keySpace}, {"", keyEnter}}}
	for _, want := range []string{keyDown, keySpace, keyEnter} {
		key, problem := c.next(m.draw())
		if key != want || problem != "" {
			t.Fatalf("pressed %q (%s), want %q", key, problem, want)
		}
		m.press(key)
	}
}

// A menu drawn in part is waited for; a row that is not there, and a marker that does not
// move, end the menu and say what it shows.
func TestAMenuThatCannotBeAnswered(t *testing.T) {
	m := &standInMenu{title: "Add?", rows: []string{"Add livecheck", "Cancel"}}
	whole := m.draw()
	c := &chooser{left: []choice{{"Cancel", keyEnter}}}
	for _, part := range []string{"", "text before a menu\r\n", whole[:len(whole)/2], whole[:len(whole)-2]} {
		if key, problem := c.next(part); key != "" || problem != "" {
			t.Errorf("%q was answered with %q %s", part, key, problem)
		}
	}
	if key, _ := c.next(whole[:len(whole)/2] + whole); key != keyDown {
		t.Errorf("pressed %q", key)
	}
	c = &chooser{left: []choice{{"Session", keyEnter}}}
	if key, problem := c.next(whole); key != keyEsc || !strings.Contains(problem, `no row "Session"`) || !strings.Contains(problem, "Add livecheck | Cancel") {
		t.Errorf("pressed %q: %s", key, problem)
	}
	c = &chooser{left: []choice{{"Cancel", keyEnter}}}
	for range maxMoves {
		if key, problem := c.next(whole); key != keyDown || problem != "" {
			t.Fatalf("pressed %q %s", key, problem)
		}
	}
	if key, problem := c.next(whole); key != keyEsc || !strings.Contains(problem, "does not come to the row") {
		t.Errorf("pressed %q: %s", key, problem)
	}
}

// On a terminal each key is pressed once the menu stands there again.
func TestAMenuOnATerminalIsAnswered(t *testing.T) {
	hasTerminal(t)
	exe := script(t, `stty raw -echo </dev/tty
at=1
draw() {
  printf '\r\033[JAdd livecheck?\r\n'
  i=0
  for r in 'Sends messages to  work' 'Add livecheck' 'Cancel'; do
    if [ $i = $at ]; then printf '❯ %s\r\n' "$r"; else printf '  %s\r\n' "$r"; fi; i=$((i+1))
  done
  printf '↑↓ move · Enter change or choose · Esc cancel\r\n'
}
draw
while :; do
  k=$(dd bs=8 count=1 2>/dev/null </dev/tty | od -An -c | tr -d ' ')
  case $k in
  *A) at=$((at-1));; *B) at=$((at+1));;
  '\r') printf 'chose %s\r\n' $at; [ $at = 1 ] && exit 0;;
  '033') printf 'left\r\n'; exit 1;;
  esac
  draw
done`)
	run := func(menu ...choice) Result {
		return (&realRunner{dir: t.TempDir(), clock: realClock{}}).Run(context.Background(),
			Cmd{Args: []string{exe}, Env: os.Environ(), Terminal: true, Detached: true, Columns: 120, Timeout: 20 * time.Second, Menu: menu})
	}
	r := run(choice{"Sends messages to", keyEnter}, choice{"Cancel", keyEnter}, choice{"Add livecheck", keyEnter})
	if out := stripEscapes(r.Stdout); r.Code != 0 || r.Problem != "" || !(strings.Index(out, "chose 0") < strings.Index(out, "chose 2") && strings.Contains(out, "chose 2")) {
		t.Fatalf("exit %d, problem %q\n%s", r.Code, r.Problem, out)
	}
	if r := run(choice{"Session", keyEnter}); !strings.Contains(r.Problem, `no row "Session"`) || r.Took > 10*time.Second {
		t.Fatalf("problem %q after %s", r.Problem, r.Took)
	}
}

// hasTerminal skips a test where the runner's terminal cannot be had.
func hasTerminal(t *testing.T) {
	t.Helper()
	f, err := startPTY(exec.Command("true"), 80)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	f.Close()
}
