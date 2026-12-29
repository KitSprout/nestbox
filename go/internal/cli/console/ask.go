package console

import (
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"nestbox/internal/textfmt"
)

// Hear starts hearing the interrupt and hang-up signals for a question:
// from here on they do not end the command, which decides what they mean.
func (r *Run) Hear() {
	if r.Sig != nil {
		return
	}
	if r.Env.Signals != nil {
		r.Sig, r.stop = r.Env.Signals()
		return
	}
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt)
	if !signal.Ignored(syscall.SIGHUP) { // as under nohup
		signal.Notify(ch, syscall.SIGHUP)
	}
	r.Sig, r.stop = ch, func() { signal.Stop(ch) }
}

// Signalled reports, and takes, a signal heard and not yet taken.
func (r *Run) Signalled() bool {
	select {
	case <-r.Sig:
		return true
	default:
		return false
	}
}

// ReadLine waits for one line typed at a prompt or a signal: the line and
// true, or false for end of input, a read error (a terminal that is gone), an
// interrupt or a hang-up. A line counts only once it ends with a newline.
func (r *Run) ReadLine() (string, bool) {
	if r.Signalled() {
		return "", false
	}
	type read struct {
		line string
		err  error
	}
	got := make(chan read, 1)
	go func() { // left blocked if a signal comes first: the command ends soon after
		line, err := r.in.ReadString('\n')
		got <- read{line, err}
	}()
	select {
	case g := <-got:
		if g.err != nil || r.Signalled() {
			return "", false
		}
		return strings.TrimSuffix(g.line, "\n"), true
	case <-r.Sig:
		return "", false
	}
}

// Keys gives the keys pressed in a menu, which end with a signal the command
// hears.
func (r *Run) Keys() io.Reader { return keys{r} }

type keys struct{ r *Run }

func (k keys) Read(p []byte) (int, error) {
	type read struct {
		text []byte
		err  error
	}
	got := make(chan read, 1)
	go func() { // left blocked if a signal comes first: the command ends soon after
		b := make([]byte, len(p))
		n, err := k.r.Env.Stdin.Read(b)
		got <- read{b[:n], err}
	}()
	select {
	case g := <-got:
		if k.r.Signalled() { // both came at once: the signal counts
			return 0, io.EOF
		}
		return copy(p, g.text), g.err
	case <-k.r.Sig:
		return 0, io.EOF
	}
}

// nothingChanged is the line of a declined change whose command names no
// line of its own.
const nothingChanged = "Nothing was changed."

// Cancelled is the line of a change the command made and the answer did not
// confirm: the command's own ("Not added."), else that nothing changed.
func (r *Run) Cancelled() string {
	if r.Cmd.Cancelled != "" {
		return r.Cmd.Cancelled
	}
	return nothingChanged
}

// MenuScreen readies the terminal for a menu: the screen it is drawn on and
// the call that puts the terminal back. False: this terminal cannot show one.
func (r *Run) MenuScreen() (screen *textfmt.Screen, restore func(), ok bool) {
	if r.Env.KeysMode == nil {
		return nil, nil, false
	}
	restore, err := r.Env.KeysMode()
	if err != nil {
		return nil, nil, false
	}
	screen = textfmt.NewScreenFor(r.Env.Stdout, r.Env.Out.Width, r.Env.Out.Mode)
	if r.JSON { // standard output holds the answer alone
		screen = textfmt.NewScreenFor(r.Env.Stderr, r.Env.Err.Width, r.Env.Err.Mode)
	}
	screen.Size = r.Env.Window
	return screen, restore, true
}
