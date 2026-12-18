package logx

import (
	"crypto/rand"
	"strings"
	"time"
)

// Correlation ids are ULIDs: 48 bits of Unix milliseconds followed by 80
// random bits, written as 26 characters of Crockford's base 32, so the text
// sorts in time order.
const cidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewCID returns a correlation id for work starting at t.
func NewCID(t time.Time) string {
	var b [16]byte
	ms := uint64(t.UnixMilli())
	for i := 5; i >= 0; i-- {
		b[i] = byte(ms)
		ms >>= 8
	}
	_, _ = rand.Read(b[6:]) // crypto/rand never fails on the supported platforms
	// 26 characters of 5 bits are 130 bits: the 128 bits of b after two zero
	// bits.
	var out [26]byte
	for i := range out {
		v := 0
		for p := 5*i - 2; p < 5*i+3; p++ {
			v <<= 1
			if p >= 0 && b[p/8]&(0x80>>(p%8)) != 0 {
				v |= 1
			}
		}
		out[i] = cidAlphabet[v]
	}
	return string(out[:])
}

// ValidCID reports whether s has the shape NewCID writes.
func ValidCID(s string) bool {
	if len(s) != 26 || s[0] > '7' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(cidAlphabet, s[i]) < 0 {
			return false
		}
	}
	return true
}
