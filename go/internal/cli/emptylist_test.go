package cli

import (
	"encoding/json"
	"testing"

	"nestbox/internal/decl"
)

func TestAnEmptyListSaysWhyWhenItsReplyTellsIt(t *testing.T) {
	l := &decl.List{Empty: "None.", EmptyBecause: []decl.EmptyReason{{Member: "recording.on", Value: "false", Line: "Recording is off."}}}
	var off, on map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"recording":{"on":false},"records":[]}`), &off)
	_ = json.Unmarshal([]byte(`{"recording":{"on":true},"records":[]}`), &on)
	if got := emptyBecause(l, off); got != "Recording is off." {
		t.Errorf("off: %q", got)
	}
	if got := emptyBecause(l, on); got != "" {
		t.Errorf("on: %q", got)
	}
}
