package clocktest

import (
	"time"
	"unsafe"
)

// withReading is t with the monotonic reading awake, the form time.Now gives.
// The time package offers no way to make one, so this writes the form it keeps
// a time in; TestAHostClockIsLikeTheRealOne fails when a Go keeps it otherwise.
func withReading(t time.Time, awake time.Duration) time.Time {
	const (
		day = 24 * 60 * 60
		// the seconds from the year 1 to 1970 and to 1885, from which the wall
		// clock's seconds count beside a monotonic reading
		to1970 = (1969*365 + 1969/4 - 1969/100 + 1969/400) * day
		to1885 = (1884*365 + 1884/4 - 1884/100 + 1884/400) * day
	)
	kept := struct {
		wall uint64 // 1 bit: it has a reading; 33 bits: seconds; 30 bits: nanoseconds
		ext  int64  // the reading
		loc  *time.Location
	}{1<<63 | uint64(t.Unix()+to1970-to1885)<<30 | uint64(t.Nanosecond()), int64(awake), t.Location()}
	return *(*time.Time)(unsafe.Pointer(&kept))
}
