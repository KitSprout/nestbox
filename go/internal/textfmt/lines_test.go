package textfmt

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

const uninstallStatement = "Uninstall nestbox and delete its data: stops 1 service, removes its system service, and deletes " +
	"/tmp/nblive-r1/data/nestbox and the entry folder /tmp/nblive-r1/entry."

func TestTheLineWriterWrapsEachWholeLineOnAStyledTerminal(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	w := New(&b, Styled, 120).LineWriter()
	fmt.Fprintln(w, uninstallStatement)
	fmt.Fprintln(w, "Kept: the folders' trust, Claude Code settings.")
	fmt.Fprint(w, "Continue? [y/N] ")
	b.WriteString("y\n") // the terminal's echo of the answer and its Enter
	w.LineEnded()
	fmt.Fprintln(w, uninstallStatement)
	got := b.String()
	for _, l := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
		if n := DisplayWidth(clean(l)); n > WrapMax {
			t.Errorf("a line of %d columns:\n%s", n, got)
		}
	}
	if !strings.Contains(got, "Kept: the folders' trust, Claude Code settings.\nContinue? [y/N] y\nUninstall") {
		t.Errorf("the question is not written as it is:\n%q", got)
	}
	if strings.Count(got, "\n") != 6 {
		t.Errorf("want each statement on two lines:\n%s", got)
	}
}

func TestTheLineWriterKeepsTheRestOfAnOpenLineAndPlainTextAsTheyAre(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	w := New(&b, Styled, 120).LineWriter()
	fmt.Fprint(w, "Continue? [y/N] ")
	fmt.Fprintln(w) // no Enter was echoed: the program ends the line
	if b.String() != "Continue? [y/N] \n" {
		t.Errorf("%q", b.String())
	}
	b.Reset()
	p := New(&b, Plain, 0).LineWriter()
	fmt.Fprintln(p, "warning: "+uninstallStatement)
	if b.String() != "warning: "+uninstallStatement+"\n" {
		t.Errorf("plain text was changed: %q", b.String())
	}
}
