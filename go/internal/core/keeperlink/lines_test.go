package keeperlink

import (
	"slices"
	"testing"

	"nestbox/internal/ipc"
)

// Lines that come one after the other reach the loop together, in their order; what comes
// between them keeps its place, and what comes once the loop has taken some goes anew.
func TestLinesReachTheLoopTogetherAndNoOtherMessageIsPassed(t *testing.T) {
	var l Lines
	line := func(s string) ipc.Message { return ipc.Message{Type: ipc.TypeChannelOut, Line: s} }
	take := func(b *Batch) (out []string) {
		for _, m := range l.Take(b) {
			out = append(out, m.Line)
		}
		return out
	}
	first := l.Add(line("a"))
	if first == nil || l.Add(line("b")) != nil || l.Add(ipc.Message{Type: ipc.TypeServiceState}) != nil {
		t.Fatal("not one batch")
	}
	second := l.Add(line("c"))
	if second == nil || !slices.Equal(take(first), []string{"a", "b"}) || l.Add(line("d")) != nil || !slices.Equal(take(second), []string{"c", "d"}) {
		t.Error("the state between them was passed")
	}
	if third := l.Add(line("e")); third == nil || !slices.Equal(take(third), []string{"e"}) {
		t.Error("what came after the loop had taken them is lost")
	}
}
