package change

import (
	"strings"
	"testing"

	"nestbox/internal/textfmt"
)

func TestARejectionThatEndsAStalledChangeNamesTheStepsAlreadyMade(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	data := []byte(`{"id":"chg-1","state":"rejected","stopped":true,"steps":"written"}`)
	if err := RenderState(data, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
		t.Fatal(err)
	}
	if want := "Stopped: change chg-1; steps already made: written.\n"; out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
	out.Reset()
	if err := RenderState([]byte(`{"id":"chg-2","state":"rejected","stopped":true}`), textfmt.New(&out, textfmt.Plain, 0)); err != nil ||
		out.String() != "Stopped: change chg-2; steps already made: none.\n" {
		t.Fatalf("got %q, %v", out.String(), err)
	}
}
