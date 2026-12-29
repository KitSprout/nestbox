package files

// Claude Code writes into a session's transcript which organisation the session was begun
// under: with the file's first lines, before the first prompt, and again every few
// records. A transcript that takes an earlier conversation along has that one's records
// too, each with the id of its own session.

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
)

// OwnerOf is the organisation that the session of the transcript at path was begun under,
// as the hash that claudecli.Auth has of one. The first record of the session itself is
// taken, from the first titleTail bytes, else from the last. "" when the file cannot be read or
// says nothing of it there, as one of a Claude Code before the record.
func OwnerOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	session := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	in := bufio.NewReaderSize(io.LimitReader(f, titleTail), titleLineMax)
	for {
		line, err := in.ReadSlice('\n')
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue // longer than any such record, and its rest is none
		case err != nil: // the end, or a line that is still being written
			return ownerIn(tailOf(f), session)
		}
		if o := ownerIn(line, session); o != "" {
			return o
		}
	}
}

// ownerIn is the first organisation that a part of a transcript names of the session.
func ownerIn(buf []byte, session string) string {
	for len(buf) > 0 {
		line, rest, whole := bytes.Cut(buf, []byte{'\n'})
		if !whole {
			return "" // still being written
		}
		buf = rest
		if o, ok := claudetext.ParseOwner(line); ok && o.Session == session && o.Organization != "" {
			return claudecli.HashID(o.Organization)
		}
	}
	return ""
}
