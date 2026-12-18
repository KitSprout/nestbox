package sessions_test

import (
	"os"
	"testing"

	"nestbox/internal/sessions"
)

func titleLine(title string) string {
	return `{"type":"custom-title","customTitle":"` + title + `","sessionId":"local-a"}`
}

func appendLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		if _, err := f.WriteString(l + "\n"); err != nil {
			t.Fatal(err)
		}
	}
}

func (w *world) titleEverywhere(id, want string) {
	w.t.Helper()
	if who := w.whoami(id); who.Title == nil || *who.Title != want {
		w.t.Fatalf("whoami title %v, want %q", who.Title, want)
	}
	if e := w.entry(id); e.Title != want {
		w.t.Fatalf("list title %q, want %q", e.Title, want)
	}
	if c, _ := w.c.Facts().Session(id); c.Title != want {
		w.t.Fatalf("published title %q, want %q", c.Title, want)
	}
	if rep := w.query(sessions.ListArgs{Title: "renamed"}); want == "renamed by hand" && ids(rep.Sessions) != id {
		w.t.Fatalf("search by the new title's words: %s", ids(rep.Sessions))
	}
}

func TestTheStoredTitleFollowsARenameInTheTranscriptAndNestboxsTitleIsNotSentAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.345", nil)
	tr := w.transcript("local-a", userLine)
	p := map[string]string{"transcript_path": tr, "session_id": "local-a"}
	w.Signal("web", "cse_a", "SessionStart", p)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"transcript_path": tr, "prompt": "Read the notes"})
	first := "web/1 Read the notes"
	appendLines(t, tr, titleLine(first), `{"type":"assistant"}`)
	w.Signal("web", "cse_a", "Stop", p)
	w.titleEverywhere("cse_a", first)

	// The user renames the session in the app: Claude Code writes the
	// new title into the transcript; the turn's end brings it in.
	appendLines(t, tr, titleLine("renamed by hand"), `{"type":"assistant"}`)
	w.Signal("web", "cse_a", "Stop", p)
	w.titleEverywhere("cse_a", "renamed by hand")

	// Later prompts, a resume and an end send no title of nestbox's own.
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"transcript_path": tr, "prompt": "again"})
	if c, _ := w.c.Facts().Session("cse_a"); c.HookTitle != "" || c.Title != "renamed by hand" {
		t.Fatalf("after the rename, a prompt: %+v", c)
	}
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"transcript_path": tr, "reason": "other"})
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"transcript_path": tr, "source": "resume"})
	if c, _ := w.c.Facts().Session("cse_a"); c.HookTitle != "" || c.Title != "renamed by hand" {
		t.Fatalf("after a resume: %+v", c)
	}
}

func TestARenameBeforeTheFirstPromptOrARestartIsNotOverwritten(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.345", nil)
	// The pre-created session took the service's name, then its start
	// title; the user renames it before saying anything.
	tr := w.transcript("local-a", titleLine("box/web"))
	p := map[string]string{"transcript_path": tr}
	w.Signal("web", "cse_a", "SessionStart", p)
	if c, _ := w.c.Facts().Session("cse_a"); c.HookTitle != "web/1" {
		t.Fatalf("the service's own name is taken for the user's: %+v", c)
	}
	appendLines(t, tr, titleLine("web/1"), titleLine("renamed by hand"))
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"transcript_path": tr, "prompt": "Read the notes"})
	if c, _ := w.c.Facts().Session("cse_a"); c.HookTitle != "" || c.Title != "renamed by hand" {
		t.Fatalf("the first prompt's title went over the user's: %+v", c)
	}

	// Another session is renamed after its start title only; the service
	// restarts and the session starts again with the same id.
	tr2 := w.transcript("local-b", titleLine("web/2"), titleLine("renamed by hand"))
	w.Signal("web", "cse_b", "SessionStart", map[string]string{"transcript_path": tr2})
	if c, _ := w.c.Facts().Session("cse_b"); c.HookTitle != "" || c.Title != "renamed by hand" {
		t.Fatalf("a start again sent nestbox's title over the user's: %+v", c)
	}
}

func TestARenameWhileIdleIsTakenByTheListAndByWhoami(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.345", nil)
	tr := w.transcript("local-a", userLine)
	p := map[string]string{"transcript_path": tr, "session_id": "local-a"}
	w.Signal("web", "cse_a", "SessionStart", p)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"transcript_path": tr, "prompt": "Read the notes"})
	appendLines(t, tr, titleLine("web/1 Read the notes"), `{"type":"assistant"}`)
	w.Signal("web", "cse_a", "Stop", p)

	// Renamed in the app while idle: no signal follows.
	appendLines(t, tr, titleLine("renamed by hand"))
	if e := w.entry("cse_a"); e.Title != "renamed by hand" {
		t.Fatalf("list title %q, want the rename", e.Title)
	}
	if c, _ := w.c.Facts().Session("cse_a"); c.Title != "renamed by hand" {
		t.Fatalf("published title %q after the list", c.Title)
	}
	appendLines(t, tr, titleLine("renamed again"))
	if who := w.whoami("cse_a"); who.Title == nil || *who.Title != "renamed again" {
		t.Fatalf("whoami title %v, want the second rename", who.Title)
	}
	// One of nestbox's own titles written later is not taken.
	appendLines(t, tr, titleLine("web/1"))
	if e := w.entry("cse_a"); e.Title != "renamed again" {
		t.Fatalf("list title %q, nestbox's own title was taken", e.Title)
	}
}
