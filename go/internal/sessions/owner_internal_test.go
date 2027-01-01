package sessions

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

func TestTheAccountOfASessionIsNotReadAgainOnceItIsKnown(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "s1.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session-owner","organizationUuid":"other","sessionId":"s1"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cv := &session{transcript: path, organization: "known"}
	if followOwner(cv); cv.organization != "known" {
		t.Errorf("now of %q", cv.organization)
	}
}

// What a worker found is known of an active session at once, and is not put in the place
// of what a signal found meanwhile.
func TestWhatAWorkerFoundOfAnActiveSessionIsTakenWhereNothingWasKnown(t *testing.T) {
	t.Parallel()
	m := New(WithProc(coretest.NewFakeProc()))
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}, WorkerTakes: func(name string) time.Duration {
		if name == "sessions.sessions.owners" {
			return time.Second
		}
		return 0
	}}, m)
	dir := t.TempDir()
	write := func(id, organization string) {
		line := ""
		if organization != "" {
			line = `{"type":"session-owner","organizationUuid":"` + organization + `","sessionId":"` + id + `"}` + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	signal := func(id string) {
		h.Signal("web", id, "UserPromptSubmit", map[string]string{"transcript_path": filepath.Join(dir, id+".jsonl")})
	}
	for _, id := range []string{"s1", "s2"} {
		write(id, "")
		signal(id)
	}
	m.readOwners()
	write("s1", "acme")
	signal("s1")
	write("s1", "other")
	write("s2", "acme")
	h.Advance(time.Second)
	for id, cv := range m.sessions {
		if cv.organization != claudecli.HashID("acme") {
			t.Errorf("%s is of %q", id, cv.organization)
		}
		if row, err := recordedSession(m, id); err != nil || row.organization != cv.organization {
			t.Errorf("%s is recorded as %+v, %v", id, row, err)
		}
	}
	if len(m.sessions) != 2 {
		t.Errorf("%d sessions", len(m.sessions))
	}
}

func recordedSession(m *Module, id string) (cv *session, err error) {
	err = m.c.Tx(func(tx *store.Tx) (err error) { cv, err = loadSession(tx, id); return })
	return cv, err
}

// shortTime is a context whose time is over after some looks at it.
type shortTime struct {
	context.Context
	looks int
}

func (c *shortTime) Err() error {
	if c.looks--; c.looks < 0 {
		return context.DeadlineExceeded
	}
	return nil
}

func TestAWorkerWhoseTimeIsOverSaysHowFarItCame(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var jobs []ownerJob
	for _, id := range []string{"s1", "s2", "s3"} {
		path := filepath.Join(dir, id+".jsonl")
		if err := os.WriteFile(path, []byte(`{"type":"session-owner","organizationUuid":"acme","sessionId":"`+id+`"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, ownerJob{id: id, transcript: path})
	}
	for looks := range 5 {
		want := min(looks, 3)
		if got := ownersOf(&shortTime{t.Context(), looks}, "", jobs); got.read != want || len(got.owners) != want {
			t.Errorf("time for %d: came to %d and found %d", looks, got.read, len(got.owners))
		}
	}
}
