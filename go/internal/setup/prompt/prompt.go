// Package prompt reads a person's answers line by line, and knows how the output
// and the answers share the lines of a terminal.
package prompt

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Lines reads answers and the pasted code line by line, so that a wait
// for input ends with the context.
type Lines struct {
	r *bufio.Reader
	// ended says the last line read ended with the Enter the terminal
	// echoed, so the cursor is already on a new line.
	ended bool
}

// lineEnder is an output that lays out whole lines (textfmt's LineWriter):
// it is told when the terminal's echo ended the line it left open.
type lineEnder interface{ LineEnded() }

// New reads from in; nil: there is no input.
func New(in io.Reader) *Lines {
	if in == nil {
		return &Lines{}
	}
	return &Lines{r: bufio.NewReader(in)}
}

// ErrNoInput: the input ended before a line came.
var ErrNoInput = errors.New("the input ended before an answer came")

// Line reads one line, without its end; at the end of input a half line is
// returned, and none is ErrNoInput.
func (l *Lines) Line(ctx context.Context) (string, error) {
	if l.r == nil {
		l.ended = false
		return "", ErrNoInput
	}
	type result struct {
		s   string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		s, err := l.r.ReadString('\n')
		ch <- result{s, err}
	}()
	select {
	case <-ctx.Done():
		l.ended = false
		return "", ctx.Err()
	case r := <-ch:
		l.ended = strings.HasSuffix(r.s, "\n")
		if r.err != nil && r.s == "" {
			return "", ErrNoInput
		}
		return strings.TrimSpace(r.s), nil
	}
}

// End moves out to a new line after an answer, unless the
// terminal's echo of Enter already did.
func (l *Lines) End(out io.Writer) {
	if !l.ended {
		fmt.Fprintln(out)
		return
	}
	if e, ok := out.(lineEnder); ok {
		e.LineEnded()
	}
}

// Counter counts what the steps print.
type Counter struct {
	W io.Writer
	N int
}

// LineEnded passes the end of an open line on to an output that lays out
// lines.
func (c *Counter) LineEnded() {
	if e, ok := c.W.(lineEnder); ok {
		e.LineEnded()
	}
}

func (c *Counter) Write(p []byte) (int, error) {
	n, err := c.W.Write(p)
	c.N += n
	return n, err
}
