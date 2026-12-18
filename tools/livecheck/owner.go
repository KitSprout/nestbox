package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// OwnerState is what the run records of the owner's files and system
// service before it starts and compares after it ends. It is read only.
type OwnerState struct {
	Global    globalState // Claude Code's global file
	GlobalErr string
	Agents    []string // the names of ~/Library/LaunchAgents/nestbox*
	Shortcut  string   // the state of ~/.local/bin/nestbox
	Login     string   // the login file: absent, or its SHA-256
	// The owner's system service as launchctl print shows it.
	ServiceLoaded bool
	ServiceState  string
	ServicePID    string
	// ChildLogs are the entries of Claude Code's folder of session
	// transcript copies, by name; ChildLogsErr when it could not be read.
	ChildLogs    map[string]childEntry
	ChildLogsErr string
}

// childEntry is one entry of the transcript copies' folder: a file's size
// and time, or for another kind Size -1.
type childEntry struct {
	Size int64
	Mod  time.Time
}

// readChildLogs reads the names, sizes and times in the folder, read only;
// a folder that is not there is empty.
func readChildLogs(dir string) (map[string]childEntry, string) {
	out := map[string]childEntry{}
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return out, ""
	}
	if err != nil {
		return out, err.Error()
	}
	for _, e := range ents {
		fi, err := os.Lstat(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		c := childEntry{Size: -1, Mod: fi.ModTime()}
		if fi.Mode().IsRegular() {
			c.Size = fi.Size()
		}
		out[e.Name()] = c
	}
	return out, ""
}

// snapshotOwner reads the owner's state.
func snapshotOwner(ctx context.Context, c Config, p Paths, l Launchd) OwnerState {
	var s OwnerState
	g, err := readGlobal(p.ClaudeJSON)
	s.Global = g
	if err != nil {
		s.GlobalErr = err.Error()
	}
	ents, _ := os.ReadDir(p.Agents)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "nestbox") {
			s.Agents = append(s.Agents, e.Name())
		}
	}
	sort.Strings(s.Agents)
	s.Shortcut = fileState(p.Shortcut)
	s.Login = fileState(p.Credentials)
	s.ChildLogs, s.ChildLogsErr = readChildLogs(p.ChildLogs)
	out, loaded, err := l.Print(ctx, c.target(defaultKeeperLabel))
	switch {
	case err != nil:
		s.ServiceState = "unknown: " + err.Error()
	case loaded:
		s.ServiceLoaded = true
		s.ServiceState = fieldOf(out, "state")
		s.ServicePID = fieldOf(out, "pid")
	default:
		s.ServiceState = "not loaded"
	}
	return s
}

// fileState describes a path without its content: absent, a link and its
// target, a file and its SHA-256, or another kind.
func fileState(path string) string {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "absent"
	case err != nil:
		return "unreadable: " + err.Error()
	case fi.Mode()&os.ModeSymlink != 0:
		t, _ := os.Readlink(path)
		return "link to " + t
	case fi.Mode().IsRegular():
		b, err := os.ReadFile(path)
		if err != nil {
			return "unreadable: " + err.Error()
		}
		sum := sha256.Sum256(b)
		return fmt.Sprintf("file of %d bytes, sha256 %s", len(b), hex.EncodeToString(sum[:8]))
	default:
		return "a " + fi.Mode().Type().String()
	}
}

// running says whether the owner's system service is loaded and running
// with a process id.
func (s OwnerState) running() bool {
	return s.ServiceLoaded && s.ServiceState == "running" && s.ServicePID != ""
}

func (s OwnerState) service() string {
	if !s.ServiceLoaded {
		return s.ServiceState
	}
	return fmt.Sprintf("%s, pid %s", s.ServiceState, s.ServicePID)
}

// describe is the state as the capture writes it.
func (s OwnerState) describe() []string {
	out := []string{
		fmt.Sprintf("~/.claude.json: %d keys under projects, remoteDialogSeen %s", len(s.Global.Projects), orAbsent(s.Global.Consent)),
		"~/Library/LaunchAgents/nestbox*: " + orNone(strings.Join(s.Agents, ", ")),
		"~/.local/bin/nestbox: " + s.Shortcut,
		"login file: " + s.Login,
		defaultKeeperLabel + ": " + s.service(),
		fmt.Sprintf("~/.claude/child-logs: %d entries", len(s.ChildLogs)),
	}
	if s.ChildLogsErr != "" {
		out = append(out, "~/.claude/child-logs could not be read: "+s.ChildLogsErr)
	}
	if s.GlobalErr != "" {
		out = append(out, "~/.claude.json could not be read: "+s.GlobalErr)
	}
	return out
}

// childLogsProblems: no copy of the run's sessions is left, and no other
// entry is gone, of another kind or smaller than before. An entry that grew
// or is new is not one: the owner's own sessions write there while the run
// goes on.
func childLogsProblems(before, after OwnerState, runCopies []string) []string {
	var out []string
	if after.ChildLogsErr != "" {
		return []string{"~/.claude/child-logs could not be read after the run: " + after.ChildLogsErr}
	}
	run := map[string]bool{}
	for _, n := range runCopies {
		run[n] = true
	}
	for _, n := range sortedNames(after.ChildLogs) {
		if run[n] {
			out = append(out, "~/.claude/child-logs: the run's session copy is still there: "+n)
		}
	}
	for _, n := range sortedNames(before.ChildLogs) {
		b := before.ChildLogs[n]
		a, ok := after.ChildLogs[n]
		switch {
		case run[n]:
		case !ok:
			out = append(out, "~/.claude/child-logs: an entry that is not the run's is gone: "+n)
		case (a.Size < 0) != (b.Size < 0):
			out = append(out, "~/.claude/child-logs: an entry that is not the run's changed its kind: "+n)
		case a.Size < b.Size:
			out = append(out, fmt.Sprintf("~/.claude/child-logs: an entry that is not the run's shrank from %d to %d bytes: %s", b.Size, a.Size, n))
		}
	}
	return out
}

// childLogsNotes says what changed there that is no failure: entries of
// the owner's sessions that grew or are new.
func childLogsNotes(before, after OwnerState, runCopies []string) string {
	run := map[string]bool{}
	for _, n := range runCopies {
		run[n] = true
	}
	grew, added := 0, 0
	for n, a := range after.ChildLogs {
		b, ok := before.ChildLogs[n]
		switch {
		case run[n]:
		case !ok:
			added++
		case a.Size > b.Size || !a.Mod.Equal(b.Mod):
			grew++
		}
	}
	return fmt.Sprintf("~/.claude/child-logs: %d entries that are not the run's grew or were written and %d are new (the owner's own sessions write there); not checked further", grew, added)
}

func sortedNames(m map[string]childEntry) []string {
	var out []string
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func orAbsent(s string) string {
	if s == "" {
		return "absent"
	}
	return s
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// compareOwner lists every difference between the owner's state before and
// after the run. runKeys are the trust keys of the run's own folders: one
// still there is told as left behind; runCopies the names of the run's
// sessions' transcript copies, the same.
func compareOwner(before, after OwnerState, runKeys, runCopies []string) []string {
	var out []string
	own := map[string]bool{}
	for _, k := range runKeys {
		own[k] = true
	}
	if before.Global.Exists != after.Global.Exists {
		out = append(out, fmt.Sprintf("~/.claude.json: present before %v, after %v", before.Global.Exists, after.Global.Exists))
	}
	if after.GlobalErr != "" {
		out = append(out, "~/.claude.json could not be read after the run: "+after.GlobalErr)
	}
	had := map[string]bool{}
	for _, k := range before.Global.Projects {
		had[k] = true
	}
	has := map[string]bool{}
	for _, k := range after.Global.Projects {
		has[k] = true
		switch {
		case !had[k] && own[k]:
			out = append(out, "~/.claude.json: the run's key under projects is still there: "+k)
		case !had[k]:
			out = append(out, "~/.claude.json: a key under projects appeared that is not the run's: "+k)
		case before.Global.Trust[k] != after.Global.Trust[k]:
			out = append(out, fmt.Sprintf("~/.claude.json: the trust of %s changed from %s to %s", k,
				orAbsent(before.Global.Trust[k]), orAbsent(after.Global.Trust[k])))
		}
	}
	for _, k := range before.Global.Projects {
		if !has[k] {
			out = append(out, "~/.claude.json: a key under projects is gone: "+k)
		}
	}
	if before.Global.Consent != after.Global.Consent {
		out = append(out, fmt.Sprintf("~/.claude.json: remoteDialogSeen changed from %s to %s",
			orAbsent(before.Global.Consent), orAbsent(after.Global.Consent)))
	}
	if b, a := strings.Join(before.Agents, ", "), strings.Join(after.Agents, ", "); b != a {
		out = append(out, fmt.Sprintf("~/Library/LaunchAgents/nestbox*: before %s, after %s", orNone(b), orNone(a)))
	}
	if before.Shortcut != after.Shortcut {
		out = append(out, fmt.Sprintf("~/.local/bin/nestbox: before %s, after %s", before.Shortcut, after.Shortcut))
	}
	if before.Login != after.Login {
		out = append(out, fmt.Sprintf("the login file changed: before %s, after %s", before.Login, after.Login))
	}
	out = append(out, childLogsProblems(before, after, runCopies)...)
	if !after.running() {
		out = append(out, defaultKeeperLabel+" is not running after the run: "+after.service())
	} else if before.ServicePID != after.ServicePID {
		out = append(out, fmt.Sprintf("%s restarted: pid %s before, %s after", defaultKeeperLabel, before.ServicePID, after.ServicePID))
	}
	return out
}
