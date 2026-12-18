package claudever

import (
	"strings"
	"testing"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

func TestTheUpdateStateNamesTheChannelTheModeAndTheLastCheck(t *testing.T) {
	e := newEnv(t, setup{})
	var u coredecl.UpdateReply
	e.Decode(e.Call(coretest.Terminal(), false, coredecl.OpUpdate, nil), &u)
	if len(u.Parts) != 1 {
		t.Fatalf("parts %+v", u.Parts)
	}
	for _, want := range []string{"in use; channel latest, update mode auto, "} {
		if !strings.Contains(u.Parts[0].Text, want) {
			t.Errorf("the text lacks %q: %q", want, u.Parts[0].Text)
		}
	}
}

func TestUpdateNowAnswersStableFieldsUnderClaude(t *testing.T) {
	e := newEnv(t, setup{})
	var u coredecl.UpdateReply
	e.Decode(e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, nil), &u)
	if len(u.Parts) != 1 || u.Parts[0].Key != "claude" {
		t.Fatalf("parts %+v", u.Parts)
	}
	st, ok := u.Parts[0].State.(map[string]any)
	if !ok || st["checking"] != true || st["channel"] == "" {
		t.Errorf("the fields: %+v", u.Parts[0].State)
	}
}
