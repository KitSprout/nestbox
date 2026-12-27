package files

// Claude Code keeps a session's title in its transcript and writes it again
// every few records as the session goes on (a title the user or a hook gave
// as "custom-title", one it made itself as "ai-title"), so the newest is
// near the end. A session opened by hand has no title in its record, so the
// transcript is read for it when a list or a search needs one; a session
// nestbox records follows the transcript's newest title at its signals.

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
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

func tailTitle(f *os.File) string {
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	start := max(0, st.Size()-titleTail)
	buf := make([]byte, st.Size()-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		return ""
	}
	buf = buf[:n]
	if start > 0 { // the first line is cut: drop it
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return ""
		}
		buf = buf[i+1:]
	}
	return titleIn(buf)
}

// titleIn finds the title in a part of a transcript: a title the user or a
// hook gave ("custom-title") over one Claude Code made ("ai-title"), a later
// one over an earlier one.
func titleIn(buf []byte) string {
	var custom, ai string
	for len(buf) > 0 {
		line := buf
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			line, buf = buf[:i], buf[i+1:]
		} else {
			buf = nil
		}
		if len(line) > titleLineMax || !bytes.Contains(line, []byte(`-title"`)) {
			continue
		}
		var rec struct {
			Type        string `json:"type"`
			CustomTitle string `json:"customTitle"`
			AITitle     string `json:"aiTitle"`
		}
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		switch {
		case rec.Type == "custom-title" && rec.CustomTitle != "":
			custom = rec.CustomTitle
		case rec.Type == "ai-title" && rec.AITitle != "":
			ai = rec.AITitle
		}
	}
	if custom != "" {
		return custom
	}
	return ai
}
