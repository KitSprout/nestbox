package textfmt

import (
	"io"
	"strings"
)

// LineWriter lays out text that a program writes as finished lines (install
// and uninstall print theirs with fmt): each whole line as prose, a line
// that starts "warning: " or "error: " as a diagnostic, so a styled terminal
// wraps it as it wraps every command's text. Text without its line end yet
// (a question waiting for its answer) goes out at once, and so does the rest
// of that line. Plain text goes through unchanged.
type LineWriter struct {
	o    *Out
	open bool // a line was begun and not ended: the rest of it goes as it is
}

// LineWriter returns the writer that lays out lines written to it on o.
func (o *Out) LineWriter() *LineWriter { return &LineWriter{o: o} }

// LineEnded says a line left open was ended outside this writer (the
// terminal's echo of the Enter that answered a question), so the next text
// starts a line of its own.
func (w *LineWriter) LineEnded() { w.open = false }

func (w *LineWriter) Write(p []byte) (int, error) {
	if w.o.mode != Styled {
		return w.o.w.Write(p)
	}
	s := string(p)
	for {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			break
		}
		line := s[:i]
		s = s[i+1:]
		if w.open {
			w.open = false
			if _, err := io.WriteString(w.o.w, line+"\n"); err != nil {
				return 0, err
			}
			continue
		}
		w.line(line)
	}
	if s != "" {
		w.open = true
		if _, err := io.WriteString(w.o.w, s); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (w *LineWriter) line(l string) {
	for _, sev := range []string{"warning", "error"} {
		if rest, ok := strings.CutPrefix(l, sev+": "); ok {
			w.o.diagnosticLines(sev, clean(rest))
			return
		}
	}
	w.o.Line(0, 2, l)
}
