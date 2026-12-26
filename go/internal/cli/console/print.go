package console

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/proc"
	"nestbox/internal/textfmt"
)

// Errf prints an error: one line on standard error, "error: <sentence>".
func (r *Run) Errf(format string, a ...any) { r.ErrOut.Diagnostic("error", fmt.Sprintf(format, a...)) }

// Note prints a line of standard error that is not an error: a cut list's
// count, the usage line that follows a usage error.
func (r *Run) Note(format string, a ...any) { r.ErrOut.Line(0, 0, fmt.Sprintf(format, a...)) }

// Prose is where a command's own words go: standard output, or standard
// error when standard output carries JSON.
func (r *Run) Prose() *textfmt.Out {
	if r.JSON {
		return r.ErrOut
	}
	return r.Out
}

// Say prints a line of the command's own words.
func (r *Run) Say(format string, a ...any) { r.Prose().Line(0, 0, fmt.Sprintf(format, a...)) }

// Usage reports a command line that cannot be run as written: its error
// line says what is wrong, and its one Usage: line, the form of the command
// (or of every command when none was found), is what to do.
func (r *Run) Usage(c *Command, format string, a ...any) int {
	form := "nestbox <command> [options]"
	if c != nil {
		form = c.Synopsis
	}
	return r.UsageError(fmt.Sprintf(format, a...), form)
}

// UsageError prints a usage error: the error line and the Usage: line, or
// with --json the error object carrying both.
func (r *Run) UsageError(what, form string) int {
	what = withoutHint(what)
	if r.JSON {
		return r.PrintError(&api.Error{Code: api.CodeBadArgs, Message: what, Exit: api.ExitUsage, Usage: ShownForm(form)})
	}
	r.Errf("%s", what)
	r.Note("Usage: %s", ShownForm(form))
	return api.ExitUsage
}

// withoutHint is an error's sentence without a last part that says what to
// run: a usage error's what-to-do part is its Usage: line.
func withoutHint(s string) string {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	if i := strings.LastIndex(s, "; "); i >= 0 && textfmt.EndsInHint(s[i:]) {
		return s[:i]
	}
	return s
}

// PrintError prints an error as text on standard error, or as JSON on
// standard output with --json, and returns its exit code.
func (r *Run) PrintError(e *api.Error) int {
	code := e.Exit
	if code < 1 || code > api.ExitNoClaude {
		code = api.ExitError
	}
	if code == api.ExitUsage && e.Usage == "" && r.Cmd.Synopsis != "" {
		// A usage error the warden found names the command's form too.
		return r.UsageError(e.Error(), r.Cmd.Synopsis)
	}
	if r.JSON {
		// The message is the text the error line carries.
		j := *e
		j.Message = textfmt.DiagnosticText(e.Message)
		b, _ := r.marshal(map[string]*api.Error{"error": &j})
		fmt.Fprintf(r.Env.Stdout, "%s\n", b)
		return code
	}
	// A message of several lines, as the reasons of a preparation, keeps
	// them under its first.
	first, rest, _ := strings.Cut(e.Error(), "\n")
	r.Errf("%s", first)
	for line := range strings.SplitSeq(rest, "\n") {
		if text := strings.TrimLeft(line, " "); text != "" {
			n := len(line) - len(text)
			r.ErrOut.Line(n, n, text)
		}
	}
	if e.Usage != "" {
		r.Note("Usage: %s", e.Usage)
	}
	return code
}

// Result prints the one line a change ends with.
func (r *Run) Result(format string, a ...any) int {
	if r.JSON {
		return r.EmitJSON(map[string]any{"message": fmt.Sprintf(format, a...), "schema": Schema})
	}
	r.Say(format, a...)
	return api.ExitOK
}

// Home is a path as it is shown: the home folder as ~.
func (r *Run) Home(path string) string { return textfmt.HomePath(path, r.Env.Layout.Home) }

// indented says whether JSON is printed indented: only when the output is a
// terminal; to a pipe or a file it is one compact line.
func (r *Run) indented() bool {
	if r.Env.Terminal {
		return true
	}
	f, ok := r.Env.Stdout.(*os.File)
	return ok && proc.IsTerminal(f.Fd())
}

// marshal encodes a value as JSON as the output asks: indented on a terminal.
func (r *Run) marshal(v any) ([]byte, error) {
	if r.indented() {
		return json.MarshalIndent(v, "", "  ")
	}
	return json.Marshal(v)
}

// Schema is the version of the JSON of an answer that gives none of its
// own. It goes up when a member is taken out or changes its meaning; a new
// member leaves it as it is.
const Schema = 1

// PrintJSON prints data as JSON with its "schema"; no data is an empty object.
// Of an answer whose form is not documented it keeps only the members --fields
// names.
func (r *Run) PrintJSON(data json.RawMessage) int {
	if len(data) == 0 {
		data = json.RawMessage("{}")
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	if m, ok := v.(map[string]any); ok {
		if _, ok := m["schema"]; !ok {
			m["schema"] = Schema
		}
		if len(r.Fields) > 0 && r.Cmd.JSON == nil {
			kept := map[string]any{}
			for _, f := range r.Fields {
				if x, ok := m[f]; ok {
					kept[f] = x
				}
			}
			v = kept
		}
	}
	return r.EmitJSON(v)
}

// EmitJSON prints a value as the JSON of the command's answer.
func (r *Run) EmitJSON(v any) int {
	b, err := r.marshal(v)
	if err != nil {
		r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	fmt.Fprintf(r.Env.Stdout, "%s\n", b)
	return api.ExitOK
}
