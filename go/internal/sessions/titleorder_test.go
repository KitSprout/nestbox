package sessions_test

import (
	"fmt"
	"strings"
	"testing"
)

// The user can name a session while the hook of its first prompt runs. What the hook
// answers is written after that, so nestbox's title stands over the user's: whatever the
// order, the user's title is the session's and goes back into it with the next prompt.
func TestATitleGivenWhileTheFirstPromptsHookRunsIsNotLost(t *testing.T) {
	t.Parallel()
	const users, again = "a name of mine", "another of mine"
	made := `{"type":"ai-title","aiTitle":"Reading the notes"}`
	for _, c := range []struct {
		name string
		// what stands in the transcript when the hook reads it, and what is written until
		// the turn ends; %s is the title that the hook gave
		before, after []string
		title, back   string // the session's title then, and what the next prompt's hook gives
	}{
		{"nobody", nil, []string{"%s"}, "%s", ""},
		{"the user before the hook", []string{titleLine(users)}, nil, users, ""},
		{"the user while the hook runs", nil, []string{titleLine(users), "%s"}, users, users},
		{"the same, written again and again", nil, []string{titleLine(users), titleLine(users), "%s", `{"type":"assistant"}`, "%s"}, users, users},
		{"the user twice while the hook runs", nil, []string{titleLine(users), titleLine(again), "%s"}, again, again},
		{"the user after the hook", nil, []string{"%s", titleLine(users)}, users, ""},
		{"the user while the hook runs and after it", nil, []string{titleLine(users), "%s", titleLine(again)}, again, ""},
		{"Claude Code before the hook", []string{made}, []string{"%s"}, "%s", ""},
		{"Claude Code while the hook runs", nil, []string{made, "%s"}, "%s", ""},
		{"Claude Code and the user while the hook runs", nil, []string{made, titleLine(users), "%s"}, users, users},
		{"Claude Code after the user's was written over", nil, []string{titleLine(users), "%s", made}, users, users},
		{"nestbox's start title written again", nil, []string{"start", "%s"}, "%s", ""},
		{"an answer that never came", nil, []string{titleLine(users)}, users, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "2.1.345", nil)
			type one struct{ id, tr, own string }
			var all []one // ten sessions each
			signal := func(x one, event string) string {
				w.Signal("web", x.id, event, map[string]string{"transcript_path": x.tr, "session_id": "local-" + x.id, "prompt": "Read the notes"})
				s, _ := w.c.Facts().Session(x.id)
				return s.HookTitle
			}
			for i := range 10 {
				x := one{id: fmt.Sprintf("cse_%d", i)}
				x.tr = w.transcript(x.id, userLine)
				start := signal(x, "SessionStart")
				appendLines(t, x.tr, append([]string{titleLine(start)}, c.before...)...)
				x.own = signal(x, "UserPromptSubmit")
				for _, l := range c.after {
					switch l {
					case "%s":
						if i%2 == 1 { // a list reads the title before the answer is written
							w.entry(x.id)
						}
						l = titleLine(x.own)
					case "start":
						l = titleLine(start)
					}
					appendLines(t, x.tr, l)
				}
				signal(x, "Stop")
				w.titleEverywhere(x.id, strings.Replace(c.title, "%s", x.own, 1))
				all = append(all, x)
			}
			w.Restart() // a warden that starts anew knows it too
			w.c = w.v.c
			for _, x := range all {
				if got := signal(x, "UserPromptSubmit"); got != c.back {
					t.Fatalf("%s: the next prompt's hook gives %q, want %q", x.id, got, c.back)
				}
				if c.back != "" {
					appendLines(t, x.tr, titleLine(c.back))
				}
				signal(x, "Stop")
				w.titleEverywhere(x.id, strings.Replace(c.title, "%s", x.own, 1))
				if got := signal(x, "UserPromptSubmit"); got != "" {
					t.Fatalf("%s: a later hook gives %q", x.id, got)
				}
			}
		})
	}
}

// The title that goes back can meet the same: a newer one of the user's wins.
func TestATitleGivenWhileTheUsersGoesBackIsNotLostEither(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.345", nil)
	tr := w.transcript("local-a", userLine)
	p := map[string]string{"transcript_path": tr, "session_id": "local-a", "prompt": "Read the notes"}
	w.Signal("web", "cse_a", "UserPromptSubmit", p)
	own := "web/1 Read the notes"
	for i := range 3 {
		users := fmt.Sprintf("renamed %d", i)
		appendLines(t, tr, titleLine(users), titleLine(own))
		w.Signal("web", "cse_a", "Stop", p)
		w.titleEverywhere("cse_a", users)
		w.Signal("web", "cse_a", "UserPromptSubmit", p)
		if s, _ := w.c.Facts().Session("cse_a"); s.HookTitle != users {
			t.Fatalf("round %d: the hook gives %q", i, s.HookTitle)
		}
		own = users
	}
}

// A session that starts can be named meanwhile as well.
func TestATitleGivenWhileTheStartsHookRunsIsNotLost(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.345", nil)
	tr := w.transcript("local-a", titleLine("box/web"))
	p := map[string]string{"transcript_path": tr, "session_id": "local-a", "prompt": "Read the notes"}
	w.Signal("web", "cse_a", "SessionStart", p)
	appendLines(t, tr, titleLine("renamed by hand"), titleLine("web/1"))
	w.Signal("web", "cse_a", "UserPromptSubmit", p)
	if s, _ := w.c.Facts().Session("cse_a"); s.HookTitle != "renamed by hand" || s.Title != "renamed by hand" {
		t.Fatalf("the first prompt: %+v", s)
	}
}

// titled is a session of web, its transcript, and a prompt in it with the title that its
// hook gives.
type titled struct {
	w      *world
	tr     string
	p      map[string]string
	prompt func(text string) string
}

const ownTitle = "web/1 Read the notes"

func newTitled(t *testing.T) *titled {
	w := newWorld(t, "2.1.345", nil)
	n := &titled{w: w, tr: w.transcript("local-a", userLine)}
	n.p = map[string]string{"transcript_path": n.tr, "session_id": "local-a"}
	n.prompt = func(text string) string {
		w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"transcript_path": n.tr, "session_id": "local-a", "prompt": text})
		s, _ := w.c.Facts().Session("cse_a")
		return s.HookTitle
	}
	return n
}

// Whoever looks while the user's title goes back changes nothing, wherever nestbox's own
// title is written again.
func TestALookWhileTheUsersTitleGoesBackChangesNothing(t *testing.T) {
	t.Parallel()
	for _, again := range [][]string{nil, {titleLine(ownTitle)}, {`{"type":"assistant"}`, titleLine(ownTitle), titleLine("web/1")}} {
		n := newTitled(t)
		n.prompt("Read the notes")
		appendLines(t, n.tr, titleLine("mine"), titleLine(ownTitle))
		n.w.Signal("web", "cse_a", "Stop", n.p)
		if got := n.prompt("go on"); got != "mine" {
			t.Fatalf("given back: %q", got)
		}
		appendLines(t, n.tr, append(again, titleLine("mine"))...)
		n.w.titleEverywhere("cse_a", "mine")
		n.w.Signal("web", "cse_a", "Stop", n.p)
		n.w.titleEverywhere("cse_a", "mine")
		if got := n.prompt("and on"); got != "" {
			t.Errorf("a later hook gives %q", got)
		}
	}
}

// An answer that no hook waited for is given again.
func TestTheUsersTitleIsGivenBackUntilItStands(t *testing.T) {
	t.Parallel()
	n := newTitled(t)
	n.prompt("Read the notes")
	appendLines(t, n.tr, titleLine("mine"), titleLine(ownTitle))
	n.w.Signal("web", "cse_a", "Stop", n.p)
	for range 3 {
		if got := n.prompt("go on"); got != "mine" {
			t.Fatalf("given back: %q", got)
		}
		appendLines(t, n.tr, `{"type":"assistant","text":"`+strings.Repeat("x", 1<<20)+`"}`, titleLine(ownTitle))
		n.w.Signal("web", "cse_a", "Stop", n.p)
		n.w.titleEverywhere("cse_a", "mine")
	}
	n.prompt("once more")
	appendLines(t, n.tr, titleLine("mine"))
	n.w.Signal("web", "cse_a", "Stop", n.p)
	if got := n.prompt("the last"); got != "" {
		t.Errorf("it stands, and the hook gives %q", got)
	}
}

// The look begins behind what stood there when the hook read, and a long record between
// the two titles hides neither.
func TestTheUsersTitleIsFoundWhateverStandsAroundIt(t *testing.T) {
	t.Parallel()
	long := `{"type":"user","message":"` + strings.Repeat("x", 300<<10) + `"}`
	t.Run("a first prompt without words", func(t *testing.T) {
		n := newTitled(t)
		n.w.Signal("web", "cse_a", "SessionStart", n.p)
		appendLines(t, n.tr, titleLine("web/1"))
		if got := n.prompt(" "); got != "web/1" {
			t.Fatalf("the first prompt's hook gives %q", got)
		}
		appendLines(t, n.tr, titleLine("mine"), titleLine("web/1"))
		n.w.Signal("web", "cse_a", "Stop", n.p)
		n.w.titleEverywhere("cse_a", "mine")
	})
	t.Run("a second start", func(t *testing.T) {
		n := newTitled(t)
		n.w.Signal("web", "cse_a", "SessionStart", n.p)
		appendLines(t, n.tr, titleLine("web/1"))
		n.w.Signal("web", "cse_a", "SessionStart", n.p)
		appendLines(t, n.tr, titleLine("mine"), titleLine("web/1"))
		if got := n.prompt("Read the notes"); got != "mine" {
			t.Fatalf("the first prompt's hook gives %q", got)
		}
	})
	t.Run("a long record", func(t *testing.T) {
		n := newTitled(t)
		appendLines(t, n.tr, long)
		n.prompt("Read the notes")
		appendLines(t, n.tr, titleLine("mine"), long, titleLine(ownTitle))
		n.w.Signal("web", "cse_a", "Stop", n.p)
		n.w.titleEverywhere("cse_a", "mine")
	})
}
