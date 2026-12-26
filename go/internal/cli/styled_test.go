package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/textfmt"
)

type styledRun struct {
	code     int
	out, err string
}

// runStyled runs a command with each stream laid out as given.
func runStyled(t *testing.T, out, errStream textfmt.Stream, c console.Client, args ...string) styledRun {
	t.Helper()
	var o, e bytes.Buffer
	code := Run(console.Env{Decls: listDecls(), Client: c, Stdout: &o, Stderr: &e, Zone: time.UTC, Out: out, Err: errStream}, args)
	return styledRun{code, o.String(), e.String()}
}

func TestAStyledTerminalGetsABoldHeaderAlignedColumnsAndKeepsATimeWholeInANarrowWindow(t *testing.T) {
	t.Parallel()
	res := runStyled(t, textfmt.Stream{Mode: textfmt.Styled, Width: 30}, textfmt.Stream{}, &rowsClient{n: 2}, "things")
	lines := strings.Split(strings.TrimRight(res.out, "\n"), "\n")
	if res.code != 0 || len(lines) != 3 || lines[0] != "\x1b[1mID    STATE  NOTE   CREATED\x1b[22m" {
		t.Fatalf("exit %d:\n%q", res.code, res.out)
	}
	if lines[1] != "t-01  open   first  2026-12-01 09:00" {
		t.Errorf("a time in a window of 30 cells is not whole: %q", lines[1])
	}
	wide := runStyled(t, textfmt.Stream{Mode: textfmt.Styled, Width: 80}, textfmt.Stream{}, &rowsClient{n: 2}, "things")
	if !strings.Contains(wide.out, "CREATED") || strings.Contains(wide.out, "...") {
		t.Errorf("a time that fits is not shown whole:\n%s", wide.out)
	}
}

func TestPlainAsksForPlainTextOnAStyledTerminalForEveryCommand(t *testing.T) {
	t.Parallel()
	styled := textfmt.Stream{Mode: textfmt.Styled, Width: 30}
	for _, args := range [][]string{{"things", "--plain"}, {"things", "show", "t-01", "--plain"}, {"help", "--plain"}, {"things", "--help", "--plain"}} {
		res := runStyled(t, styled, styled, &rowsClient{n: 2}, args...)
		if strings.Contains(res.out+res.err, "\x1b") {
			t.Errorf("%v: an escape code in %q %q", args, res.out, res.err)
		}
	}
	res := runStyled(t, styled, styled, &rowsClient{n: 2}, "things", "--plain")
	if !strings.Contains(res.out, "t-01  open  first  2026-12-01 09:00\n") || strings.Contains(res.out, "...") {
		t.Errorf("plain rows are whole and two spaces apart: %q", res.out)
	}
}

func TestEachStreamIsStyledOnItsOwnAndAWarningNamesItsSeverity(t *testing.T) {
	t.Parallel()
	c := clientFunc(func(req api.Request) (api.Response, error) {
		r, _ := api.Reply(map[string]any{"things": []any{}})
		r.Notices = []string{"Claude Code is older than 2.1.321; services were not started."}
		return r, nil
	})
	styled := textfmt.Stream{Mode: textfmt.Styled, Width: 80}
	res := runStyled(t, textfmt.Stream{}, styled, c, "things")
	if res.out != "" || res.err != "\x1b[1mwarning\x1b[22m: Claude Code is older than 2.1.321; services were not started\nNo things.\n" {
		t.Errorf("out %q err %q", res.out, res.err)
	}
	res = runStyled(t, styled, textfmt.Stream{}, c, "things", "--json")
	if strings.Contains(res.out, "\x1b") || strings.Contains(res.err, "\x1b") {
		t.Errorf("JSON and the plain stream carry no escape code: %q %q", res.out, res.err)
	}
}

func TestAnErrorAndAUsageErrorAreOneLineEachOnStandardError(t *testing.T) {
	t.Parallel()
	res := runStyled(t, textfmt.Stream{}, textfmt.Stream{}, &rowsClient{}, "things", "--nope")
	if res.code != api.ExitUsage || res.err != "error: unknown option --nope\nUsage: nestbox things [--folder <name>] [--since <t>] [--all] [-v] [--json]\n" {
		t.Errorf("%+v", res)
	}
}

func TestHelpIsAnsweredWithoutTheWardenAndHasTheOneSkeleton(t *testing.T) {
	t.Parallel()
	c := &rowsClient{}
	res := runStyled(t, textfmt.Stream{}, textfmt.Stream{}, c, "things", "--help")
	if res.code != 0 || len(c.reqs) != 0 {
		t.Fatalf("exit %d, %d requests", res.code, len(c.reqs))
	}
	prev := -1
	for _, h := range []string{"Usage:", "Options:", "Examples:"} {
		i := strings.Index(res.out, h)
		if i <= prev {
			t.Errorf("%s is missing or out of order:\n%s", h, res.out)
		}
		prev = i
	}
	res = runStyled(t, textfmt.Stream{Mode: textfmt.Styled, Width: 80}, textfmt.Stream{}, c, "help", "things")
	if !strings.Contains(res.out, "\x1b[1mCommands:\x1b[22m") || !strings.Contains(res.out, "things show <id>") {
		t.Errorf("a noun's help:\n%s", res.out)
	}
}

// A command that waits long for its answer says on standard error what it
// waits for, at a person's terminal only: a session's command, a pipe
// or --plain gets no such line.
func TestACommandThatWaitsSaysWhatForOnAPersonsTerminalOnly(t *testing.T) {
	t.Parallel()
	c := clientFunc(func(req api.Request) (api.Response, error) { return api.Reply(map[string]any{}) })
	styled := textfmt.Stream{Mode: textfmt.Styled, Width: 80}
	if res := runStyled(t, textfmt.Stream{}, styled, c, "things", "run"); !strings.HasPrefix(res.err, "Running the things...\n") {
		t.Errorf("at a terminal: err %q", res.err)
	}
	for _, args := range [][]string{{"things", "run"}, {"things", "run", "--plain"}} {
		errStream := textfmt.Stream{}
		if len(args) == 3 {
			errStream = styled
		}
		if res := runStyled(t, textfmt.Stream{}, errStream, c, args...); strings.Contains(res.err, "Running") {
			t.Errorf("%v: err %q", args, res.err)
		}
	}
	if res := runStyled(t, textfmt.Stream{}, styled, c, "things"); res.err != "" && strings.Contains(res.err, "...") {
		t.Errorf("a command without a waiting line printed %q", res.err)
	}
}
