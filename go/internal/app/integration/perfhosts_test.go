package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// perfEnv names the folder in which tools/perf leaves its orders and finds
// the hosts it asked for. Only that program sets it.
const perfEnv = "NESTBOX_PERF"

// perfOrders is what tools/perf asks for (orders.json): one host for each
// side, each running its own executable.
type perfOrders struct {
	// Runner is the program each host's session runs beside its hooks: what
	// it starts is a process of that session, which the warden takes hooks
	// and tool calls from.
	Runner []string `json:"runner"`
	Sides  []struct {
		Name    string `json:"name"`
		Exe     string `json:"exe"`
		Example string `json:"example"`
	} `json:"sides"`
}

// perfHost is one host as tools/perf finds it (<side>.json).
type perfHost struct {
	Home    string   `json:"home"`
	Env     []string `json:"env"`
	Exe     string   `json:"exe"`
	Tool    []string `json:"tool"` // the tool process, as the session starts it
	Session string   `json:"session"`
	// Hooks is the command line of each hook event, from the plugin the
	// side's own warden wrote.
	Hooks  map[string][]string `json:"hooks"`
	Traces string              `json:"traces"` // the folder of the hooks' trace lines
}

// Not a test of the program: it keeps one isolated host up for each side
// tools/perf compares, until that program closes this one's standard input.
func TestHostsForComparingVersions(t *testing.T) {
	dir := os.Getenv(perfEnv)
	if dir == "" {
		t.Skip("only tools/perf runs it, with " + perfEnv)
	}
	scenario(t)
	var o perfOrders
	b, err := os.ReadFile(filepath.Join(dir, "orders.json"))
	if err != nil || json.Unmarshal(b, &o) != nil {
		t.Fatalf("the orders %s cannot be read: %v", b, err)
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(done)
	}()
	for _, side := range o.Sides {
		t.Run(side.Name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if t.Failed() { // the others wait on: say so at once
					_ = os.WriteFile(filepath.Join(dir, side.Name+".failed"), nil, 0o600)
				}
			}()
			m, h := perfHostUp(t, dir, side.Name, side.Exe, side.Example, o.Runner)
			b, err := json.Marshal(h)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, side.Name+".json")
			if err := os.WriteFile(file+".tmp", b, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(file+".tmp", file); err != nil {
				t.Fatal(err)
			}
			<-done
			m.stopSystemService()
		})
	}
}

// perfHostUp starts a host that runs exe, with the entry online, that version's example
// extension added where exe has extensions, and runner started by the
// entry's session with the side's name as its last argument.
func perfHostUp(t *testing.T, dir, side, exe, example string, runner []string) (*host, perfHost) {
	t.Helper()
	// The stand-in session runs its first command for a hook: for the event
	// Perf that is the runner.
	command := filepath.Join(dir, side+".sh")
	m, records, session := sessionHostOf(t, program{exe: exe}, func(c *fakeclaude.Session) {
		c.IDs, c.Hooks = true, true
		var line []string
		for _, a := range append(append([]string{}, runner...), side) {
			line = append(line, shellQuote(a))
		}
		script := fmt.Sprintf("#!/bin/sh\nif [ \"$2\" = Perf ]; then exec %s; fi\nexec %s \"$@\"\n",
			strings.Join(line, " "), shellQuote(c.Command[0]))
		if err := os.WriteFile(command, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		c.Command[0] = command
	}, nil)
	m.waitEntryOnline("online", isOnline)
	if r := m.command("extensions"); r.code == 0 {
		m.termAnswer = menuUp + menuDown // as the menu stands: Enter adds it
		// A version that has no such example, or whose own cannot be added, has its
		// cases left out for that side, as one without extensions.
		if out, code := m.onTerminal("extensions", "add", example); code != 0 && side != "old" {
			t.Fatalf("adding the example extension: exit %d\n%s", code, out)
		}
		notes := filepath.Join(m.home, "notes")
		if err := os.MkdirAll(notes, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(notes, "venue.txt"), []byte("call Dana\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pid, id := liveService(t, m, records, session, "")
	in := filepath.Join(session, strconv.Itoa(pid), "hook.Perf.run.in")
	if err := os.WriteFile(in, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h := perfHost{Home: m.home, Env: m.p.env(m.home), Exe: exe, Session: fakeclaude.LocalID(id),
		Tool: []string{m.data("versions", "nestbox", "test", "nestbox"), "mcp"}, Hooks: map[string][]string{},
		Traces: m.data("logs", "hooks")}
	files, _ := filepath.Glob(m.data("versions", "nestbox", "*", "plugin", "hooks", "hooks.json"))
	if len(files) != 1 {
		t.Fatalf("the host's plugin: %q", files)
	}
	for event, line := range pluginHooks(t, files[0]) {
		h.Hooks[event] = line
	}
	return m, h
}

// pluginHooks is the command line of each hook event in a plugin's
// hooks.json.
func pluginHooks(t *testing.T, file string) map[string][]string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for event, groups := range f.Hooks {
		e := groups[0].Hooks[0]
		out[event] = append([]string{e.Command}, e.Args...)
	}
	return out
}
