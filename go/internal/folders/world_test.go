package folders_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/folders"
	"nestbox/internal/ipc"
)

// world is a warden with the folder list, a stand-in for the launch module
// (which gives every service an executable), a stand-in for the online module
// (which says a service is online once its process runs) and a stand-in for
// the modules that hold things aimed at a folder.
type world struct {
	version  string // the Claude Code version the services run, from the data location
	t        *testing.T
	h        *coretest.Harness
	mod      *folders.Module
	projects string
	served   map[string]bool
	impact   map[string][]string
	removed  []core.FolderRemoved
	busy     map[string]bool
	noOnline bool
	delivery map[string][]any // what is set to come into each folder's sessions, as the inbox says
	c        core.Core
}

type standIn struct{ w *world }

func (s standIn) Name() string         { return "standin" }
func (s standIn) Declare(d *decl.Decl) { d.Code(codeOther) }

// codeOther stands for an action event another module raises for a folder.
var codeOther = events.Define("other_trouble", events.Action, events.Doc("Something of a folder needs the user."))

func (s standIn) Start(c core.Core) error {
	s.w.c = c
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		d.Exe, d.Args = "/c/claude", []string{"remote-control"}
		if s.w.version != "" {
			d.Exe = c.Layout().ClaudeExe(s.w.version)
		}
	}))
	c.Contribute(core.DeliveryReader(func(folder string) records.Delivery {
		return records.Delivery{Items: append([]any{}, s.w.delivery[folder]...)}
	}))
	c.Contribute(core.ImpactPart(func(folder string, k core.ImpactKind) []string {
		switch k {
		case core.ImpactRemove:
			return s.w.impact[folder]
		case core.ImpactEnable:
			return s.w.impact["enable:"+folder]
		}
		return nil
	}))
	for _, f := range c.Facts().Folders() {
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), s.w.busy[f]))
	}
	c.On(core.OnFact(facts.FactEnabled, core.Observe, func(ch facts.Change) {
		if _, ok := ch.New.(bool); ok {
			c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(ch.Key), s.w.busy[ch.Key]))
		}
	}))
	c.On(core.OnNotify(core.NotifyFolderRemoved, core.Act, func(d any) { s.w.removed = append(s.w.removed, d.(core.FolderRemoved)) }))
	return nil
}

// onlineModule says a folder is online once the keeper reports its service
// running, as the online module will.
type onlineModule struct{ w *world }

func (o onlineModule) Name() string       { return "online" }
func (o onlineModule) Declare(*decl.Decl) {}
func (o onlineModule) Start(c core.Core) error {
	c.On(core.OnKeeper(func(m ipc.Message) {
		if m.Type == ipc.TypeServiceState && m.Proc != nil && !o.w.noOnline {
			state := ""
			if m.Proc.State == ipc.StateRunning {
				state = "online"
			}
			c.Publish(facts.SetOnline(ipc.Folder(m.Proc.Name), facts.Verdict{State: state}))
		}
	}))
	return nil
}

func newWorld(t *testing.T) *world {
	t.Helper()
	return newWorldAsking(t, func(context.Context, string, []string, string) (claudetext.Trust, error) {
		return claudetext.Trust{}, errors.New("unknown command")
	})
}

// newWorldAsking is newWorld with ask in Claude Code's place for the question
// about its trust in a folder.
func newWorldAsking(t *testing.T, ask folders.TrustQuery) *world {
	t.Helper()
	return newWorldOf(t, "", ask)
}

// newWorldOf is newWorldAsking with the services on a version of the data location.
func newWorldOf(t *testing.T, version string, ask folders.TrustQuery) *world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, version: version, projects: root, served: map[string]bool{}, impact: map[string][]string{}, busy: map[string]bool{}}
	w.mod = folders.New(folders.WithServed(func(p string) bool { return w.served[p] }), folders.WithTrustQuery(ask))
	w.h = coretest.New(t, coretest.Options{}, w.mod, standIn{w}, onlineModule{w})
	return w
}

// dir makes a project folder.
func (w *world) dir(elem ...string) string {
	w.t.Helper()
	p := filepath.Join(append([]string{w.projects}, elem...)...)
	if err := os.MkdirAll(p, 0o755); err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) globalFile() string { return w.h.Layout.GlobalConfig() }

func (w *world) writeGlobal(s string) {
	w.t.Helper()
	if err := os.WriteFile(w.globalFile(), []byte(s), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) readGlobal() string {
	b, _ := os.ReadFile(w.globalFile())
	return string(b)
}

func (w *world) foldersToml() string {
	b, _ := os.ReadFile(w.h.Layout.FolderSettings())
	return string(b)
}

// propose sends a change operation from a terminal and returns the proposal.
func (w *world) propose(op string, args any) (change.Proposed, api.Response) {
	w.t.Helper()
	r := w.h.Call(coretest.Terminal(), true, op, args)
	var p change.Proposed
	if r.OK {
		w.h.Decode(r, &p)
	}
	return p, r
}

// confirm types the code shown for a proposal.
func (w *world) confirm(p change.Proposed) {
	w.t.Helper()
	r := w.h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID})
	if !r.OK {
		w.t.Fatalf("confirm %s: %+v", p.ID, r.Error)
	}
}

// do proposes a change and confirms it.
func (w *world) do(op string, args any) change.Proposed {
	w.t.Helper()
	p, r := w.propose(op, args)
	if !r.OK {
		w.t.Fatalf("%s: %+v", op, r.Error)
	}
	if p.NeedsConfirm {
		w.confirm(p)
	}
	return p
}

// add adds a folder and confirms; it returns the short name.
func (w *world) add(path string, short string) string {
	w.t.Helper()
	p := w.do(folders.KindAdd, folders.AddContent{Path: path, Folder: short})
	return w.shortOf(p.ID)
}

// shortOf reads the short name a change of an add chose from its target.
func (w *world) shortOf(id string) string {
	var rec change.RecordReply
	w.h.Decode(w.h.Call(coretest.Terminal(), false, coredecl.OpShow, change.IDArgs{ID: id}), &rec)
	f := strings.Fields(rec.Target)
	if len(f) != 2 || f[0] != "folder" {
		w.t.Fatalf("target %q", rec.Target)
	}
	return f[1]
}

func (w *world) state(id string) string {
	var s change.StateReply
	w.h.Decode(w.h.Call(coretest.Terminal(), false, coredecl.OpStatus, change.IDArgs{ID: id}), &s)
	return s.State
}

// stateOf is the state the status derives from the core's facts.
func (w *world) stateOf(short string) string {
	f := w.h.W.Facts()
	switch en, _ := f.Enabled(short); {
	case !en:
		return "disabled"
	case !f.PathPresent(short):
		return "missing"
	}
	return f.Online(ipc.Folder(short)).State
}

func (w *world) errCode(r api.Response) string {
	w.t.Helper()
	if r.OK || r.Error == nil {
		w.t.Fatalf("expected a refusal, got %+v", r)
	}
	return r.Error.Code
}

func (w *world) keeperSpec(short string) (ipc.LaunchSpec, bool) {
	specs, _, _ := w.h.Keeper.State()
	s, ok := specs[ipc.Folder(short)]
	return s, ok
}

func (w *world) disabled() (out []string) {
	_, off, _ := w.h.Keeper.State()
	for _, svc := range off {
		out = append(out, svc.Name)
	}
	return out
}

func (w *world) advance(d time.Duration) { w.h.Advance(d) }

func jsonOf(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// trustedIn reports whether a global file records the folder's key as trusted.
func trustedIn(file, key string) bool {
	var doc struct {
		Projects map[string]map[string]any `json:"projects"`
	}
	if json.Unmarshal([]byte(file), &doc) != nil {
		return false
	}
	return doc.Projects[key]["hasTrustDialogAccepted"] == true
}

func coretestTerminal() core.Caller { return coretest.Terminal() }

// setBusy says whether a folder has a turn running.
func (w *world) setBusy(folder string, busy bool) {
	w.busy[folder] = busy
	w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(folder), busy))
	w.h.Settle()
}

// contributed is a field the folders module gave the status.
func (w *world) contributed(short, field string) any {
	return w.c.Status().Folders[short][field].Value
}

// jump moves the clock by d in one step; each timer that is due then runs
// once. It is the cheap way over a long span with nothing to see between.
func (w *world) jump(d time.Duration) {
	w.h.Clock.Advance(d)
	w.h.Settle()
}
