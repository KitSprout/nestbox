package blocked_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/blocked"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
)

// world stands in for the inbox: it holds the core so a test can hand it a
// refused input as the inbox's write path does.
type world struct {
	t *testing.T
	c core.Core
}

func (w *world) Name() string       { return "world" }
func (w *world) Declare(*decl.Decl) {}
func (w *world) Start(c core.Core) error {
	w.c = c
	_, _ = c.SettingsFiles().Reload()
	return nil
}

func newWorld(t *testing.T) (*world, *coretest.Harness) {
	t.Helper()
	w := &world{t: t}
	h := coretest.New(t, coretest.Options{Folders: []string{}}, w, blocked.New())
	return w, h
}

// settings writes host.toml and has the warden read it.
func (w *world) settings(h *coretest.Harness, text string) {
	w.t.Helper()
	path := h.Layout.HostSettings()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("schema = 2\n"+text), 0o600); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		w.t.Fatal(err)
	}
	w.c.Notify(core.NotifySettings, nil)
	h.Settle()
}

// refuse hands the core a refused message and returns the answer.
func (w *world) refuse(h *coretest.Harness, content string) core.KeptRef {
	w.t.Helper()
	ref := w.c.Keep(core.Refused{Kind: "message", Sender: "box/web/1", Target: "box/docs", Time: h.Clock.Now(),
		Reason: "scope", Content: []byte(content)})
	h.Settle()
	return ref
}

func (w *world) sweep(h *coretest.Harness) {
	w.t.Helper()
	w.c.Notify(core.NotifySweep, core.Sweep{At: h.Clock.Now()})
	h.Settle()
}

func list(t *testing.T, h *coretest.Harness, a blocked.ListArgs) blocked.ListReply {
	t.Helper()
	var r blocked.ListReply
	h.Decode(h.Call(coretest.Terminal(), false, blocked.OpList, a), &r)
	return r
}

func read(t *testing.T, h *coretest.Harness, id string) (blocked.ReadReply, api.Response) {
	t.Helper()
	resp := h.Call(coretest.Terminal(), true, blocked.OpRead, blocked.IDArgs{ID: id})
	var r blocked.ReadReply
	if resp.OK {
		h.Decode(resp, &r)
	}
	return r, resp
}

func fileOf(h *coretest.Harness, id string) string {
	return filepath.Join(h.Layout.SecretsBlocked(), id+".json")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func status(t *testing.T, w *world) map[string]any {
	t.Helper()
	v, ok := w.c.Status().Host["inbox.blocked"]
	if !ok {
		t.Fatalf("no inbox.blocked in the status: %+v", w.c.Status().Host)
	}
	b, _ := json.Marshal(v.Value)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func contains(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}
