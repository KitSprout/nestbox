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
		once, err := Encode(e)
		if err != nil {
			t.Fatalf("%s\ncannot be written again: %v", line, err)
		}
		again, refused := decodeAny(once)
		if refused != nil {
			t.Fatalf("%s\nis written as\n%s\nand refused: %v", line, once, refused)
		}
		if twice, err := Encode(again); err != nil || !bytes.Equal(once, twice) {
			t.Fatalf("%s\nand then\n%s", once, twice)
		}
	})
}
