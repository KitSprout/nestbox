package text

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// present writes a message as the inbox does: a head, the body, and a line where it
// was cut.
func present(name, body string) Message {
	return Message{Body: body, Present: func(max int) string {
		s, cut := body, ""
		if n := utf8.RuneCountInString(s); n > max {
			s, cut = string([]rune(s)[:max]), fmt.Sprintf("\n[cut %d]", n-max)
		}
		return "[" + name + "]\n| " + strings.ReplaceAll(s, "\n", "\n| ") + cut
	}}
}

func TestMessagesComeInWholeWhereTheyFit(t *testing.T) {
	long := strings.Repeat("é", 8000)
	got, took, _ := Fit(9000, nil, []Message{present("a", long)})
	if took != 1 || !strings.Contains(got, long) || strings.Contains(got, "cut") {
		t.Errorf("one alone: %d, %.80s", took, got)
	}
	got, took, fits := Fit(9000, []string{"a line"}, []Message{present("a", long[:4000]), present("b", "short")})
	if took != 2 || !fits[0] || !strings.HasPrefix(got, "a line\n[a]\n") || !strings.HasSuffix(got, "[b]\n| short") || strings.Contains(got, "cut") {
		t.Errorf("two that fit: %d, %.80s", took, got)
	}
}

func TestOneAloneIsCutAtTheRoomAndSeveralAtTheirShare(t *testing.T) {
	got, took, _ := Fit(9000, nil, []Message{present("a", strings.Repeat("x", 12000))})
	if n := utf8.RuneCountInString(got); took != 1 || n > 9000 || n < 8900 || !strings.Contains(got, "\n[cut 3") {
		t.Errorf("one of 12,000: %d of %d characters", took, n)
	}
	var three []Message
	for _, name := range []string{"a", "b", "c"} {
		three = append(three, present(name, strings.Repeat(name, 4000)))
	}
	got, took, _ = Fit(9000, nil, three)
	if took != 3 || strings.Count(got, "\n[cut 2500]") != 3 {
		t.Errorf("three of 4,000: %d, %d cut", took, strings.Count(got, "[cut 2500]"))
	}
}

func TestWhatDoesNotFitIsCountedAndWaits(t *testing.T) {
	var many []Message
	for i := range 12 {
		many = append(many, present(fmt.Sprint(i), strings.Repeat("x", 3000)))
	}
	for room := 0; room <= 9000; room += 37 {
		for _, lines := range [][]string{nil, {"a line", "another line of some length, which takes room"}} {
			got, took, fits := Fit(room, lines, many)
			if n := utf8.RuneCountInString(got); n > room {
				t.Fatalf("room %d: %d characters", room, n)
			}
			if rest := more(len(many) - took); room > 200 && !strings.HasSuffix(got, rest) || took == len(many) || len(fits) != len(lines) {
				t.Fatalf("room %d: took %d, %.200q", room, took, got)
			}
			if strings.Count(got, "\n| ") != took {
				t.Fatalf("room %d: took %d and gave fewer", room, took)
			}
		}
	}
	if got, took, fits := Fit(10, []string{"longer than that"}, nil); got != "" || took != 0 || fits[0] {
		t.Errorf("%q %d %v", got, took, fits)
	}
}

// A body of many short lines grows by its marks, and stays within the room.
func TestABodyOfManyLinesStaysWithinTheRoom(t *testing.T) {
	for _, n := range []int{500, 3000, 9000} {
		got, took, _ := Fit(5000, nil, []Message{present("a", strings.Repeat("a\n", n))})
		if c := utf8.RuneCountInString(got); took != 1 || c > 5000 {
			t.Errorf("%d lines: %d, %d characters", n, took, c)
		}
	}
}
