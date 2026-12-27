package claudecheck

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestATextIsFoundWhereverTheReadsCutIt(t *testing.T) {
	t.Parallel()
	const want = "--keep-environment"
	for at := range 40 {
		text := strings.Repeat("x", at) + want + "yy"
		for _, size := range []int{1, 7, 64} {
			if ok, err := holdsTexts(context.Background(), strings.NewReader(text), []string{want}, size); err != nil || !ok[0] {
				t.Fatalf("at %d, %d at a time: %v %v", at, size, ok, err)
			}
		}
	}
	if ok, err := holdsTexts(context.Background(), strings.NewReader("--keep-environmen t"), []string{want}, 4); err != nil || ok[0] {
		t.Fatalf("found in a text without it: %v %v", ok, err)
	}
}

func TestAProgramFileThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()
	if ok, err := KeepsEnvironment(context.Background(), filepath.Join(t.TempDir(), "none")); ok || err == nil {
		t.Fatalf("%v %v", ok, err)
	}
}

func TestSeveralTextsAreLookedForInOneReading(t *testing.T) {
	t.Parallel()
	texts := []string{"a long text", "text", "not there", "b"}
	for _, size := range []int{1, 5, 64} {
		got, err := holdsTexts(context.Background(), strings.NewReader("xx a long text xx"), texts, size)
		if err != nil || !slices.Equal(got, []bool{true, true, false, false}) {
			t.Errorf("%d at a time: %v %v", size, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := holdsTexts(ctx, strings.NewReader("b"), texts, 4); got != nil || err == nil {
		t.Errorf("after a cancel: %v %v", got, err)
	}
}
