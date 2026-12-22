package textfmt

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// assistantVars are set in an assistant's shell.
var assistantVars = []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "AI_AGENT"}

// ModeFor decides a stream's mode: styled only when it is a terminal, TERM is
// not dumb, NO_COLOR is unset (set to an empty value counts as set, which the
// caller's env function reports with any non-empty text), none of the
// assistant variables is set and no Claude Code process is among the
// ancestors. The ancestors are asked last, only when everything else says
// styled.
func ModeFor(terminal bool, env func(string) string, ancestorsHaveClaude func() bool) Mode {
	if !terminal || env("TERM") == "dumb" || env("NO_COLOR") != "" {
		return Plain
	}
	for _, v := range assistantVars {
		if env(v) != "" {
			return Plain
		}
	}
	if ancestorsHaveClaude != nil && ancestorsHaveClaude() {
		return Plain
	}
	return Styled
}

// WidthFor is the width of styled text: the terminal's window (0 when there
// is none), else COLUMNS when it is a positive number, else the default.
func WidthFor(window int, env func(string) string) int {
	if window > 0 {
		return window
	}
	if n, err := strconv.Atoi(env("COLUMNS")); err == nil && n > 0 {
		return n
	}
	return DefaultWidth
}

// Window is the width and the height in cells of the terminal on fd, 0 when
// fd is none or does not say.
func Window(fd uintptr) (columns, rows int) {
	ws, err := unix.IoctlGetWinsize(int(fd), unix.TIOCGWINSZ)
	if err != nil {
		return 0, 0
	}
	return int(ws.Col), int(ws.Row)
}

// Stream is how one output stream of a command is laid out.
type Stream struct {
	Mode  Mode
	Width int
}
