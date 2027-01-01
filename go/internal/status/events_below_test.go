package status

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestEventsThatSayTheSameShareAParagraphAndOthersNameTheirIDs(t *testing.T) {
	row := func(id, code, what string) map[string]json.RawMessage {
		m := map[string]json.RawMessage{"todo": json.RawMessage("null")}
		for k, v := range map[string]string{"id": id, "code": code, "what": what} {
			m[k], _ = json.Marshal(v)
		}
		return m
	}
	got := belowEvents([]map[string]json.RawMessage{row("evt-9", "a", "Same."), row("evt-8", "b", "Alone."), row("evt-7", "a", "Same."), row("evt-6", "a", "Other.")})
	if want := []string{"evt-9, evt-7 a: Same.", "b: Alone.", "evt-6 a: Other."}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
