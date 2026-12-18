package files

import (
	"strings"
	"testing"
)

func custom(t string) string {
	return `{"type":"custom-title","customTitle":"` + t + `","sessionId":"s"}`
}

func TestTheNewestTitleAtTheEndWinsAfterARename(t *testing.T) {
	p := write(t, strings.Join([]string{custom("web/1 Fix the build"), `{"type":"user"}`,
		custom("web/1 Fix the build"), `{"type":"assistant"}`, custom("my own name"), `{"type":"assistant"}`}, "\n")+"\n")
	if got := LatestTitle(p); got != "my own name" {
		t.Fatalf("LatestTitle = %q", got)
	}
	if got := TitleOf(p); got != "my own name" {
		t.Fatalf("TitleOf = %q", got)
	}
}

func TestATitleIsFoundPastAVeryLongRecordAndOnlyTheEndIsRead(t *testing.T) {
	long := `{"type":"user","message":{"content":"` + strings.Repeat("x", 3*titleTail) + `"}}`
	p := write(t, custom("first")+"\n"+long+"\n"+custom("renamed")+"\n"+`{"type":"assistant"}`+"\n")
	if got := LatestTitle(p); got != "renamed" {
		t.Fatalf("after a long line: %q", got)
	}
	// A title only before a long record is out of the end's reach: the
	// read stays bounded and says nothing rather than reading it all.
	p = write(t, custom("early")+"\n"+long+"\n")
	if got := LatestTitle(p); got != "" {
		t.Fatalf("a title beyond the end's reach was read: %q", got)
	}
	// A list's read of a hand-opened session still finds it in the head.
	if got := TitleOf(p); got != "early" {
		t.Fatalf("TitleOf from the head: %q", got)
	}
}

func TestAnAITitleCountsOnlyWithoutAGivenOne(t *testing.T) {
	p := write(t, `{"type":"ai-title","aiTitle":"Plan the release"}`+"\n")
	if got := LatestTitle(p); got != "Plan the release" {
		t.Fatalf("ai title: %q", got)
	}
	p = write(t, custom("given")+"\n"+`{"type":"ai-title","aiTitle":"Plan the release"}`+"\n")
	if got := LatestTitle(p); got != "given" {
		t.Fatalf("a given title loses to an ai one: %q", got)
	}
	if got := LatestTitle(p + ".missing"); got != "" {
		t.Fatalf("a missing file: %q", got)
	}
}
