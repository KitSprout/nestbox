package form

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"nestbox/internal/textfmt"
)

// Of a history the first step and the newest 100 are kept, with how many were left out between
// them and what these say that is asked for later. One that an earlier version left longer is
// shortened by its next step.
func TestAHistoryKeepsItsFirstStepAndTheNewest(t *testing.T) {
	step := func(i int) Step { return Step{What: StepState, State: StateUnread, Note: fmt.Sprint(i)} }
	long := []Step{{What: StepWritten}, {What: StepReassigned}, {What: StepState, State: StateFailed, Note: OtherHostNote + "x"}}
	for i := range 5000 {
		long = append(long, step(i))
	}
	one := []Step{}
	for i, s := range long {
		one = ShortSteps(append(one, s))
		if want := min(i+1, 101); len(one) != want {
			t.Fatalf("after %d steps there are %d", i+1, len(one))
		}
		if i == 100 && one[1].LeftOut != 0 {
			t.Fatalf("101 steps leave out %d", one[1].LeftOut)
		}
	}
	for name, got := range map[string][]Step{"one after the other": one, "at once": ShortSteps(long)} {
		if len(got) != 101 || got[0].What != StepWritten || got[1].Note != "4900" || got[100].Note != "4999" || got[1].LeftOut != 4902 || got[2].LeftOut != 0 {
			t.Errorf("%s: %d steps, %+v, %+v, %+v", name, len(got), got[0], got[1], got[len(got)-1])
		}
		if !WasHandedOver(got) || !ForOtherHost(got) {
			t.Errorf("%s: it was handed over %v, is for another host %v", name, WasHandedOver(got), ForOtherHost(got))
		}
	}
	if got := ShortSteps(long[3:200]); WasHandedOver(got) || ForOtherHost(got) {
		t.Error("what no step said is said")
	}
	// In words the gap has a line of its own, where it is.
	data, err := json.Marshal(Row{Message: Message{ID: "msg-1", Body: "x"}, Status: Status{State: StateUnread, Steps: one}})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := RenderRead(data, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
		t.Fatal(err)
	}
	if _, after, _ := strings.Cut(out.String(), "\nHistory:\n"); strings.Count(after, "\n") != 102 || !strings.HasPrefix(strings.SplitAfterN(after, "\n", 2)[1], "  (4902 more, no longer kept)\n") {
		t.Errorf("in words:\n%s", out.String()[:600])
	}
}
