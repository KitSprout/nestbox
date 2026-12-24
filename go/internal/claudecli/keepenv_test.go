package claudecli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestATextIsFoundWhereverTheReadsCutIt(t *testing.T) {
	t.Parallel()
	const want = "--keep-environment"
	for at := range 40 {
		text := strings.Repeat("x", at) + want + "yy"
		for _, size := range []int{1, 7, 64} {
			if ok, err := holdsText(context.Background(), strings.NewReader(text), []byte(want), size); !ok || err != nil {
				t.Fatalf("at %d, %d at a time: %v %v", at, size, ok, err)
			}
		}
	}
	if ok, err := holdsText(context.Background(), strings.NewReader("--keep-environmen t"), []byte(want), 4); ok || err != nil {
		t.Fatalf("found in a text without it: %v %v", ok, err)
	}
}

func TestAProgramFileThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()
	if ok, err := KeepsEnvironment(context.Background(), filepath.Join(t.TempDir(), "none")); ok || err == nil {
		t.Fatalf("%v %v", ok, err)
	}
}
