package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// The words nestbox's own text does not use. A quoted part of a line (text
// in double quotes, or after "said: ", which is how the program quotes
// another program's words) is not read, nor are the phrase "machine-readable"
// and the servers Claude Code itself has: "MCP servers", also where a terminal
// wraps between the two, and their count beside a key of its settings.
var (
	bannedWord  = regexp.MustCompile(`(?i)\b(machines?|servers?)\b`)
	quotedPart  = regexp.MustCompile(`"[^"]*"|“[^”]*”`)
	saidPart    = regexp.MustCompile(`(?i)\bsaid: .*$`)
	allowPhrase = regexp.MustCompile(`(?i:\bmachine-readable\b)|\bMCP(\s+)servers\b|\b(?:mcp|(?:en|dis)abledMcpjson)Servers +\d+ servers?\b`)
	escapeCode  = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]|\x1b\\][^\x07]*\x07")
)

// stripEscapes removes terminal escape codes and carriage returns.
func stripEscapes(s string) string {
	return strings.ReplaceAll(escapeCode.ReplaceAllString(s, ""), "\r", "")
}

// wordProblems finds the banned words in a command's output.
func wordProblems(stream, text string) []string {
	var out []string
	text = stripEscapes(text)
	lines := strings.Split(text, "\n")
	for i, read := range strings.Split(allowPhrase.ReplaceAllString(text, "$1"), "\n") { // $1 keeps a line's end
		read = saidPart.ReplaceAllString(quotedPart.ReplaceAllString(read, ""), "")
		if w := bannedWord.FindAllString(read, -1); len(w) > 0 {
			out = append(out, fmt.Sprintf("%s line %d uses %q: %s", stream, i+1, strings.Join(w, ", "), lines[i]))
		}
	}
	return out
}

// diagnostic is a line of the error diagnostic form, one line by design
// that the terminal wraps.
var diagnostic = regexp.MustCompile(`^(error|warning): `)

// lonePath is a line that holds one path and nothing else.
var lonePath = regexp.MustCompile(`^ *[~/]\S*$`)

// widthProblems holds a command's output to the layout rules of its form.
// Plain form (not a terminal) is never cut or wrapped, so it has no width,
// but carries no escape code. On a terminal of a given width every line
// fits it, the one-line diagnostics aside and a path wider than the terminal,
// which is not split and has a line of its own.
func widthProblems(stream, text string, terminal bool, columns int) []string {
	var out []string
	if !terminal {
		if escapeCode.MatchString(text) {
			out = append(out, stream+" in plain form carries terminal escape codes")
		}
		return out
	}
	for i, l := range strings.Split(stripEscapes(text), "\n") {
		if n := utf8.RuneCountInString(l); n > columns && !diagnostic.MatchString(l) && !lonePath.MatchString(l) {
			out = append(out, fmt.Sprintf("%s line %d is %d columns wide on a terminal of %d: %s", stream, i+1, n, columns, l))
		}
	}
	return out
}

// exitProblem checks a command's exit code.
func exitProblem(r Result, want int) []string {
	if r.Problem != "" {
		return []string{"the command did not end by itself: " + r.Problem}
	}
	if r.Code != want {
		return []string{fmt.Sprintf("exit code %d, expected %d", r.Code, want)}
	}
	return nil
}

// statusDoc is the part of status --json the run reads; the system service
// comes with --verbose.
type statusDoc struct {
	Schema        int
	Version       string // of the nestbox that runs
	Host          string
	SystemService systemService
	Folders       []map[string]any
	Events        []eventRow
}

type systemService struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
}

// eventRow is one event as status --json and events --json give it.
type eventRow struct {
	ID     string `json:"id"`
	Code   string `json:"code"`
	Folder string `json:"folder"`
	State  string `json:"state"`
	What   string `json:"what"`
}

func parseStatus(s string) (statusDoc, error) {
	var a struct {
		Schema  int    `json:"schema"`
		Host    string `json:"host"`
		Nestbox struct {
			Version string `json:"version"`
		} `json:"nestbox"`
		Install struct {
			SystemService systemService `json:"system_service"`
		} `json:"install"`
		Folders []map[string]any `json:"folders"`
		Events  []eventRow       `json:"events"`
	}
	err := json.Unmarshal([]byte(s), &a)
	return statusDoc{a.Schema, a.Nestbox.Version, a.Host, a.Install.SystemService, a.Folders, a.Events}, err
}

// folderState is a folder's state, "" when it is not listed.
func (d statusDoc) folderState(short string) string {
	for _, f := range d.Folders {
		if f["folder"] == short {
			s, _ := f["state"].(string)
			if s == "" {
				return "unknown"
			}
			return s
		}
	}
	return ""
}

// unexpectedEvents lists the open events whose code is not allowed. The status
// holds open events alone; one that says a state is an earlier version's.
func (d statusDoc) unexpectedEvents(allowed []string) []string {
	ok := map[string]bool{}
	for _, c := range allowed {
		ok[c] = true
	}
	var out []string
	for _, e := range d.Events {
		if (e.State == "open" || e.State == "") && !ok[e.Code] {
			out = append(out, fmt.Sprintf("open event %s %s (folder %s): %s", e.ID, e.Code, orNone(e.Folder), e.What))
		}
	}
	return out
}
