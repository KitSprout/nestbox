package files

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func reply(model string, sec int, in, created, read int64, extra string) string {
	return fmt.Sprintf(`{"type":"assistant"%s,"timestamp":"2026-12-01T10:00:%02dZ","message":{"model":%q,"usage":`+
		`{"input_tokens":%d,"cache_creation_input_tokens":%d,"cache_read_input_tokens":%d}}}`, extra, sec, model, in, created, read)
}

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTheLastMainThreadReplyGivesTheThreeTokenCountsItsTimeAndItsModel(t *testing.T) {
	p := write(t, strings.Join([]string{
		reply("claude-opus-4-8", 1, 1, 1, 1, ""),
		reply("claude-sonnet-4-6", 5, 10, 200, 3000, ""),
		reply("claude-haiku-4-5", 9, 7, 7, 7, `,"isSidechain":true`),
		reply("<synthetic>", 10, 0, 0, 0, ""),
		`{"type":"user","message":{"content":"x"}}`,
		`not json`,
	}, "\n")+"\n")
	f, err := LastContext(p)
	if err != nil || f.Used != 3210 || f.Model != "claude-sonnet-4-6" || f.At.Second() != 5 {
		t.Fatalf("figure %+v, error %v", f, err)
	}
}

func TestATranscriptWithNoModelReplyGivesNoFigure(t *testing.T) {
	f, err := LastContext(write(t, `{"type":"user","message":{"content":"x"}}`+"\n"))
	if err != nil || f.Model != "" || f.Used != 0 {
		t.Fatalf("figure %+v, error %v", f, err)
	}
	if _, err := LastContext(filepath.Join(t.TempDir(), "none.jsonl")); err == nil {
		t.Fatal("a missing transcript read without an error")
	}
}

func TestOnlyTheEndOfALongTranscriptIsReadAndItsCutFirstLineIsDropped(t *testing.T) {
	var b strings.Builder
	b.WriteString(reply("claude-opus-4-8", 1, 99, 99, 99, "") + "\n")
	pad := `{"type":"user","message":{"content":"` + strings.Repeat("x", 4000) + `"}}` + "\n"
	for b.Len() < contextReadTail+8192 {
		b.WriteString(pad)
	}
	b.WriteString(reply("claude-opus-4-8", 7, 1, 2, 3, "") + "\n")
	f, err := LastContext(write(t, b.String()))
	if err != nil || f.Used != 6 || f.At.Second() != 7 {
		t.Fatalf("figure %+v, error %v", f, err)
	}
	// With the newest reply cut away, the old one lies beyond the tail and is not found.
	long := reply("claude-opus-4-8", 1, 99, 99, 99, "") + "\n" + strings.Repeat(pad, contextReadTail/len(pad)+3)
	f, err = LastContext(write(t, long))
	if err != nil || f.Model != "" {
		t.Fatalf("a reply beyond the tail was read: %+v %v", f, err)
	}
}
