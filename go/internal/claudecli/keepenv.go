package claudecli

import (
	"bytes"
	"context"
	"io"
	"os"
)

// Start options of a service that begins without a session. KeepEnvironment
// is what lets its later sessions outlive the service: with NoFirstSession
// alone Claude Code archives them, and drops the folder's environment,
// whenever the service stops. So nestbox passes both or neither.
const (
	NoFirstSession  = "--no-create-session-in-dir"
	KeepEnvironment = "--keep-environment"
)

// KeepsEnvironment reports whether the Claude Code program file exe knows
// KeepEnvironment. The option is not in the remote-control help (2.1.352;
// the service names it itself when it stops), so the program file's own text
// is searched; it has been there since 2.1.339.
func KeepsEnvironment(ctx context.Context, exe string) (bool, error) {
	f, err := os.Open(exe)
	if err != nil {
		return false, err
	}
	defer f.Close()
	return holdsText(ctx, f, []byte(KeepEnvironment), 1<<20)
}

// holdsText reports whether r holds want, reading size bytes at a time.
func holdsText(ctx context.Context, r io.Reader, want []byte, size int) (bool, error) {
	buf, kept := make([]byte, len(want)+size), 0
	for ctx.Err() == nil {
		n, err := r.Read(buf[kept:])
		if bytes.Contains(buf[:kept+n], want) {
			return true, nil
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		// The end may hold the text's first part.
		tail := min(kept+n, len(want)-1)
		copy(buf, buf[kept+n-tail:kept+n])
		kept = tail
	}
	return false, ctx.Err()
}
