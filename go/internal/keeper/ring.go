package keeper

import "sync"

// keeperOutputBuffer is the memory kept for each of a service's standard
// output and standard error: a fixed block overwritten in a circle, not
// interpreted.
//
//nestbox:fixed keeper_output_buffer
const keeperOutputBuffer = 256 * 1024

// Ring keeps the newest bytes written to it.
type Ring struct {
	mu      sync.Mutex
	buf     []byte
	w       int // next write position
	full    bool
	written int64 // bytes ever written: a mark of where output stands (Snapshot)
}

// NewRing returns a ring of size bytes.
func NewRing(size int) *Ring { return &Ring{buf: make([]byte, size)} }

// Write never fails; older bytes are overwritten.
func (r *Ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(p)
	r.written += int64(n)
	size := len(r.buf)
	if size == 0 {
		return n, nil
	}
	if len(p) >= size {
		copy(r.buf, p[len(p)-size:])
		r.w = 0
		r.full = true
		return n, nil
	}
	first := copy(r.buf[r.w:], p)
	if first < len(p) {
		copy(r.buf, p[first:])
		r.full = true
	}
	r.w = (r.w + len(p)) % size
	if r.w == 0 && len(p) > 0 {
		r.full = true
	}
	return n, nil
}

// Written is how many bytes were ever written to the ring.
func (r *Ring) Written() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.written
}

// Snapshot returns a copy of the kept bytes, oldest first, and how many bytes
// were ever written: the byte written as number m (counting from 0) is at
// index m - (written - len(kept)) of the copy, when it is still kept.
func (r *Ring) Snapshot() ([]byte, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bytesLocked(), r.written
}

// Bytes returns a copy of the kept bytes, oldest first.
func (r *Ring) Bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bytesLocked()
}

func (r *Ring) bytesLocked() []byte {
	if !r.full {
		return append([]byte(nil), r.buf[:r.w]...)
	}
	out := make([]byte, 0, len(r.buf))
	out = append(out, r.buf[r.w:]...)
	return append(out, r.buf[:r.w]...)
}
