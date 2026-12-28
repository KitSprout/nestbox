package integration

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// sessionTitles gives each listed session's title by its id.
func (m *host) sessionTitles() map[string]string {
	m.t.Helper()
	r := m.command("sessions", "--json")
	var l struct {
		Sessions []struct{ ID, Title string } `json:"rows"`
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &l) != nil {
		m.t.Fatalf("sessions: %s", r)
	}
	out := map[string]string{}
	for _, s := range l.Sessions {
		out[s.ID] = s.Title
	}
	return out
}

// A session titled by nestbox at its first prompt and then renamed in the
// app is listed with the new name once its transcript holds it, and
// nestbox sends no title of its own over it after that.
func TestARenamedSessionIsListedWithItsNewNameAndNestboxSendsNoTitleOverIt(t *testing.T) {
	scenario(t)
	build := under
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) {
		c.IDs, c.Hooks, c.Turns, c.Transcript = true, true, true, true
	}, func(m *host) {
		// A Claude Code that takes titles from hooks.
		// The stand-in the verified install's wrapper runs.
		w, err := os.ReadFile(build.layout(m.home).ClaudeExe("2.1.350"))
		_, exe, _ := strings.Cut(string(w), "exec '")
		exe, _, _ = strings.Cut(exe, "'")
		if err != nil || exe == "" {
			t.Fatalf("the verified install's wrapper: %q, %v", w, err)
		}
		build.plantClaude(t, m.home, exe, fakeclaude.DefaultVersion)
	})
	m.waitEntryOnline("online", registered)
	pid, _ := liveService(t, m, records, session, "")
	ask(t, session, pid, "check", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	var id string
	if !within(commandTime, func() bool {
		for k, v := range m.sessionTitles() {
			if strings.HasSuffix(v, " check") {
				id = k
			}
		}
		return id != ""
	}) {
		t.Fatalf("no session titled from its first prompt: %v", m.sessionTitles())
	}
	// The app's rename: the stand-in writes it to the transcript. It looks for
	// requests all the time, so it is given a whole one.
	dir := filepath.Join(session, strconv.Itoa(pid))
	in := filepath.Join(dir, "rename.app.in")
	if err := os.WriteFile(in+".tmp", []byte("renamed by hand"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(in+".tmp", in); err != nil {
		t.Fatal(err)
	}
	if !within(commandTime, func() bool { _, err := os.Stat(filepath.Join(dir, "rename.app.out")); return err == nil }) {
		t.Fatal("the rename was not taken")
	}
	ask(t, session, pid, "again", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if !within(commandTime, func() bool { return m.sessionTitles()[id] == "renamed by hand" }) {
		t.Fatalf("the rename is not listed: %v", m.sessionTitles())
	}
	var transcript string
	_ = filepath.WalkDir(m.home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jsonl") && filepath.Base(filepath.Dir(filepath.Dir(p))) == "projects" {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "renamed by hand") {
				transcript = p
			}
		}
		return nil
	})
	b, err := os.ReadFile(transcript)
	if err != nil {
		t.Fatalf("the session's transcript: %v", err)
	}
	got := string(b)
	after := got[strings.Index(got, `"customTitle":"renamed by hand"`):]
	if i := strings.LastIndex(after, `"customTitle":"`); !strings.HasPrefix(after[i:], `"customTitle":"renamed by hand"`) ||
		strings.Count(after, `"customTitle":"`) != strings.Count(after, `"customTitle":"renamed by hand"`) {
		t.Fatalf("a title went over the user's after the rename:\n%s", got)
	}
	m.stopSystemService()
}
