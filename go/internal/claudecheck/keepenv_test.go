package claudecheck

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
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
	if ok, err := HoldsTexts(context.Background(), filepath.Join(t.TempDir(), "none"), "a text"); ok != nil || err == nil {
		t.Fatalf("%v %v", ok, err)
	}
}

func TestSeveralTextsAreLookedForInOneReading(t *testing.T) {
	t.Parallel()
	texts := []string{"a long text", "text", "not there", "b", "later"}
	for _, size := range []int{1, 5, 64} {
		got, err := holdsTexts(context.Background(), strings.NewReader("xx a long text xx later"), texts, size)
		if err != nil || !slices.Equal(got, []bool{true, true, false, false, true}) {
			t.Errorf("%d at a time: %v %v", size, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := holdsTexts(ctx, strings.NewReader("b"), texts, 4); got != nil || err == nil {
		t.Errorf("after a cancel: %v %v", got, err)
	}
}

// A file that cannot be read to its end says nothing of a text not found yet.
func TestAReadingThatBreaksOffIsAnErrorUnlessAllWasFound(t *testing.T) {
	t.Parallel()
	broken := func() io.Reader {
		return io.MultiReader(strings.NewReader("a text"), iotest.ErrReader(errors.New("broken")))
	}
	if got, err := holdsTexts(context.Background(), broken(), []string{"text"}, 64); err != nil || !got[0] {
		t.Errorf("found before it: %v %v", got, err)
	}
	if got, err := holdsTexts(context.Background(), broken(), []string{"text", "other"}, 64); err == nil || got != nil {
		t.Errorf("one missing: %v %v", got, err)
	}
}
