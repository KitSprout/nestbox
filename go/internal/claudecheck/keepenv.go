package claudecheck

import (
	"bytes"
	"context"
	"io"
	"os"
	"slices"

	"nestbox/internal/claudecli"
)

// KeepsEnvironment reports whether the Claude Code program file exe knows
// claudecli.KeepEnvironment. The option is not in the remote-control help
// (2.1.352; the service names it itself when it stops), so the program file's
// own text is searched; it has been there since 2.1.339.
func KeepsEnvironment(ctx context.Context, exe string) (bool, error) {
	held, err := HoldsTexts(ctx, exe, claudecli.KeepEnvironment)
	return err == nil && held[0], err
}

// HoldsTexts reports of each text whether the program file exe holds it, with
// one reading of the file for all.
func HoldsTexts(ctx context.Context, exe string, texts ...string) ([]bool, error) {
	f, err := os.Open(exe)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return holdsTexts(ctx, f, texts, 1<<20)
}

// holdsTexts reports of each text whether r holds it, reading size bytes at a
// time.
func holdsTexts(ctx context.Context, r io.Reader, texts []string, size int) ([]bool, error) {
	held, longest := make([]bool, len(texts)), 1
	for _, t := range texts {
		longest = max(longest, len(t))
	}
	buf, kept := make([]byte, longest+size), 0
	for ctx.Err() == nil {
		n, err := r.Read(buf[kept:])
		for i, t := range texts {
			held[i] = held[i] || bytes.Contains(buf[:kept+n], []byte(t))
		}
		if err == io.EOF || !slices.Contains(held, false) {
			return held, nil
		}
		if err != nil {
			return nil, err
		}
		// The end may hold a text's first part.
		tail := min(kept+n, longest-1)
		copy(buf, buf[kept+n-tail:kept+n])
		kept = tail
	}
	return nil, ctx.Err()
}
