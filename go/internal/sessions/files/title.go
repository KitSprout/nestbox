package files

// Claude Code keeps a session's title in its transcript and writes it again
// every few records as the session goes on (a title the user or a hook gave
// as "custom-title", one it made itself as "ai-title"), so the newest is
// near the end. A session opened by hand has no title in its record, so the
// transcript is read for it when a list or a search needs one; a session
// nestbox records follows the transcript's newest title at its signals.

import (
	"bytes"
	"io"
	"os"

	"nestbox/internal/claudetext"
)

// How much of a transcript a title read takes.
//
//nestbox:fixed sessions_title_read
const (
	// titleTail is what it takes of the end: the newest title is well within
	// it, unless very long records were written after it.
	titleTail = 256 << 10
	// titleRead is what it takes of the head when the end holds none.
	titleRead = 2 << 20
)

// titleLineMax is the longest line decoded as a title record, which is short.
const titleLineMax = 64 << 10

// TitleOf is the newest title the transcript at path records: read from
// its end, else from its head. "" when the file cannot be read or records
// none.
func TitleOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if t := tailTitle(f); t != "" {
		return t
	}
	buf, err := io.ReadAll(io.NewSectionReader(f, 0, titleRead))
	if err != nil && len(buf) == 0 {
		return ""
	}
	return titleIn(buf)
}

// LatestTitle is the newest title the end of the transcript at path
// records, at most titleTail bytes read; "" when the file cannot be read or
// its end records none.
func LatestTitle(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	return tailTitle(f)
}

// End is where the transcript at path ends now; 0 when it cannot be read.
func End(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

// GivenBefore looks in the transcript at path, from the offset on, for the first record of
// the title gave, and tells the last title before it that a hook or the user gave and that
// is not own. over says that the look is done: gave was found, or as much was written since
// as a read of the head takes.
func GivenBefore(path string, from int64, gave string, own func(string) bool) (title string, over bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	buf, err := io.ReadAll(io.NewSectionReader(f, from, titleRead))
	if err != nil {
		return "", false
	}
	full := len(buf) == titleRead
	for len(buf) > 0 {
		var line []byte
		line, buf = cutLine(buf)
		if len(line) > titleLineMax {
			continue
		}
		t, ok := claudetext.ParseTitle(line)
		switch {
		case !ok || !t.Given:
		case t.Text == gave:
			return title, true
		case !own(t.Text):
			title = t.Text
		}
	}
	return title, full
}

// cutLine is the first line of buf, and what follows it.
func cutLine(buf []byte) (line, rest []byte) {
	if i := bytes.IndexByte(buf, '\n'); i >= 0 {
		return buf[:i], buf[i+1:]
	}
	return buf, nil
}

func tailTitle(f *os.File) string { return titleIn(tailOf(f)) }

// tailOf is the whole lines among the last titleTail bytes of a file; nil when it cannot
// be read.
func tailOf(f *os.File) []byte {
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	start := max(0, st.Size()-titleTail)
	buf := make([]byte, st.Size()-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		return nil
	}
	buf = buf[:n]
	if start > 0 { // the first line is cut: drop it
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return nil
		}
		buf = buf[i+1:]
	}
	return buf
}

// titleIn finds the title in a part of a transcript: a title the user or a
// hook gave ("custom-title") over one Claude Code made ("ai-title"), a later
// one over an earlier one.
func titleIn(buf []byte) string {
	var custom, ai string
	for len(buf) > 0 {
		var line []byte
		line, buf = cutLine(buf)
		if len(line) > titleLineMax {
			continue
		}
		switch t, ok := claudetext.ParseTitle(line); {
		case ok && t.Given:
			custom = t.Text
		case ok:
			ai = t.Text
		}
	}
	if custom != "" {
		return custom
	}
	return ai
}
