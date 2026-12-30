package sessions_test

import (
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/store"
)

// webRemoved has the folders' records say that web was removed.
func (w *world) webRemoved() {
	w.c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
		return records.FolderRecords{Known: []records.KnownFolder{{Short: "web", Path: "/srv/web", Retired: true}}}, nil
	}))
}

// The service of a removed folder ends after the removal, and its sessions' last hooks come
// then: none brings a session, and with it the folder, back into the status.
func TestTheLastHooksOfARemovedFolderBringNothingBack(t *testing.T) {
	t.Parallel()
	for name, recorded := range map[string]bool{"the removal recorded": true, "no record to read": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "2.1.358", nil)
			w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
			w.RemoveFolder("web")
			w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "web", Path: "/srv/web"})
			w.Settle()
			if recorded {
				w.webRemoved()
				w.Signal("web", "cse_b", "SessionStart", nil)
			}
			w.Signal("web", "cse_a", "Stop", nil)
			if row, ok := w.c.Status().Folders["web"]; ok {
				t.Errorf("the status has it: %+v", row)
			}
			if es := w.list(true); len(es) != 1 || es[0].State != "folder_removed" {
				t.Errorf("the sessions: %+v", es)
			}
		})
	}
}

// A session that an earlier version kept as active under a removed folder is one of a removed
// folder from the next start on.
func TestAStartMarksTheSessionsLeftOfARemovedFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Signal("docs", "cse_b", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.v.known = []records.KnownFolder{{Short: "docs", Path: "/srv/docs"}, {Short: "web", Path: "/srv/web", Retired: true}}
	w.Restart()
	w.c = w.v.c
	w.Settle()
	for id, want := range map[string]string{"cse_a": "folder_removed", "cse_b": "active"} {
		if e := w.entry(id); e.State != want {
			t.Errorf("%s: %+v, want %s", id, e, want)
		}
	}
	if _, there := w.c.Facts().Session("cse_a"); there {
		t.Error("it is known as active")
	}
}
