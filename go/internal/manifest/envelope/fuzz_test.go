package envelope

import (
	"bytes"
	"testing"
)

// Whatever comes, the reader ends, and what it takes is written again in a form
// that it takes as the same.
func FuzzDecode(f *testing.F) {
	for _, e := range samples() {
		line, err := Encode(e)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(line)
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		e, refused := Decode(line)
		if refused != nil {
			return
		}
		if a, ok := e.Body.(*Answer); ok {
			a.Of = nil
		}
		once, err := Encode(e)
		if err != nil {
			return // longer than a line once it is written without shortcuts
		}
		again, refused := Decode(once)
		if refused != nil {
			t.Fatalf("%s\nis written as\n%s\nand refused: %v", line, once, refused)
		}
		if a, ok := again.Body.(*Answer); ok {
			a.Of = nil
		}
		if twice, err := Encode(again); err != nil || !bytes.Equal(once, twice) {
			t.Fatalf("%s\nand then\n%s", once, twice)
		}
	})
}
