package keeper

import (
	"bytes"
	"testing"
)

func TestRingKeepsNewest(t *testing.T) {
	r := NewRing(8)
	_, _ = r.Write([]byte("abcdef"))
	_, _ = r.Write([]byte("ghijkl"))
	if got := string(r.Bytes()); got != "efghijkl" {
		t.Fatalf("ring holds %q, want the newest 8 bytes", got)
	}
}

func TestRingLargeWrite(t *testing.T) {
	r := NewRing(4)
	n, err := r.Write([]byte("0123456789"))
	if n != 10 || err != nil {
		t.Fatalf("Write returned %d, %v", n, err)
	}
	if got := string(r.Bytes()); got != "6789" {
		t.Fatalf("ring holds %q", got)
	}
}

func TestRingDefaultSize(t *testing.T) {
	r := NewRing(keeperOutputBuffer)
	big := bytes.Repeat([]byte("x"), 300*1024)
	_, _ = r.Write(big)
	if len(r.Bytes()) != 256*1024 {
		t.Fatalf("ring holds %d bytes, want 256 KB", len(r.Bytes()))
	}
}

// Snapshot's count places a mark taken before a write in the kept bytes,
// also once the ring has wrapped.
func TestRingSnapshotMarks(t *testing.T) {
	r := NewRing(8)
	_, _ = r.Write([]byte("abc"))
	mark := r.Written()
	_, _ = r.Write([]byte("defg"))
	b, n := r.Snapshot()
	if i := int64(len(b)) - (n - mark); string(b[i:]) != "defg" {
		t.Fatalf("after the mark %q (all %q)", b[i:], b)
	}
	_, _ = r.Write([]byte("hij")) // wraps: "cdefghij"
	b, n = r.Snapshot()
	if i := int64(len(b)) - (n - mark); string(b) != "cdefghij" || string(b[i:]) != "defghij" {
		t.Fatalf("after the mark %q (all %q)", b[i:], b)
	}
}
