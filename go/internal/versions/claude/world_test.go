package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/kept"
)

const (
	oldV     = "2.1.350"
	newV     = "2.1.351"
	platform = "darwin-arm64"
)

func content(v string) []byte { return []byte("#!/bin/sh\necho " + v + "\n") }

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// world stands in for what the module meets: install's record of the
// verified version, the busy source and the online verdicts, which follow
// the keeper's service states (online unless bad names the version the
// service runs).
type world struct {
	jobs coretest.Jobs // those of the other modules
	c    core.Core
	busy map[string]bool
	bad  map[string]string // version -> the verdict state its services get
	// limited are the versions whose services are online but limited.
	limited map[string]bool
	rows    []string // extra rows of versions (SQL values)
	noInst  bool
	// installV is the version install recorded; oldV when empty.
	installV string
	delay    string // update.switch_delayed_after, when set
	// update is more lines of the host file's [update] table.
	update string
	// list, when set, makes the world the folder list (so a test can remove
	// a folder) instead of the harness.
	list []string
	// checked is when a warden before this one last checked, finding nothing.
	checked time.Time
	// late has the verdict on a service follow its state only after the module
	// under test has seen that state, as the online module's does.
	late bool
	// runs is each folder's running run, or the last that ended.
	runs map[string]facts.Run
	// starts is how often each folder's service was started, badIn the verdict that
	// the new version's service gets in a folder, lacks the folders whose launch
	// spec cannot be built.
	starts map[string]int
	badIn  map[string]string
	lacks  map[string]bool
	// beforeStart is called when a folder's service was seen to run anew.
	beforeStart func(folder string)
	// cwd gives every folder but c the path /srv/<name> in its launch spec.
	cwd bool
}

func newWorld() *world {
	return &world{busy: map[string]bool{}, bad: map[string]string{}, limited: map[string]bool{}, runs: map[string]facts.Run{},
		starts: map[string]int{}, badIn: map[string]string{}, lacks: map[string]bool{}}
}

func (w *world) Name() string { return "world" }
func (w *world) Declare(d *decl.Decl) {
	d.Table("setup_steps")
	d.Migration(decl.Migration{Version: 1,
		SQL: `CREATE TABLE setup_steps (name TEXT PRIMARY KEY, value TEXT NOT NULL, at INTEGER NOT NULL)`})
}
func (w *world) Start(c core.Core) error {
	w.c = c
	_ = w.jobs.Start(c)
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		if w.lacks[folder] {
			d.Missing = "a test's input"
		}
	}))
	if w.cwd {
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
			if folder != "c" {
				d.Cwd = "/srv/" + folder
			}
		}))
	}
	for _, f := range w.list {
		c.Publish(facts.SetEnabled(f, true))
	}
	c.On(core.OnService(facts.FactService, decl.JudgedOnline, core.Judge, func(ch facts.Change) {
		p, ok := ch.New.(ipc.ServiceProc)
		if !ok {
			return
		}
		if r := facts.RunOf(p); r != (facts.Run{}) && r != w.runs[ch.Service.Name] {
			w.starts[ch.Service.Name]++
			w.runs[ch.Service.Name] = r
			if w.beforeStart != nil {
				w.beforeStart(ch.Service.Name)
			}
		}
		v := facts.Verdict{State: "online"}
		if p.State != ipc.StateRunning {
			v = facts.Verdict{State: "down", Reason: "stopped"}
		} else if sp, _ := c.Facts().Spec(ch.Service); w.limited[c.Layout().ClaudeVersionOf(sp.Exe)] {
			v.Limited = true
		} else if w.bad[c.Layout().ClaudeVersionOf(sp.Exe)] != "" {
			v = facts.Verdict{State: w.bad[c.Layout().ClaudeVersionOf(sp.Exe)], Reason: "not_online_after_start"}
		}
		if sp, _ := c.Facts().Spec(ch.Service); w.badIn[ch.Service.Name] != "" && c.Layout().ClaudeVersionOf(sp.Exe) == newV {
			v = facts.Verdict{State: w.badIn[ch.Service.Name], Reason: "not_online_after_start"}
		}
		v.Run = w.runs[ch.Service.Name]
		if w.late {
			c.At(c.Now(), core.Act, "world.verdict", func() { c.Publish(facts.SetOnline(ch.Service, v)) })
			return
		}
		c.Publish(facts.SetOnline(ch.Service, v))
	}))
	if w.delay != "" || w.update != "" {
		reg, err := settings.NewRegistry(keySwitchDelayed, keyMode, coredecl.KeyCheckInterval, coredecl.KeyCheckFailedAfter, coredecl.KeyRestart, coredecl.KeyIdleLimit)
		if err != nil {
			return err
		}
		text := string(settings.NewFile(settings.HostFile)) + "[update]\n" + w.update
		if w.delay != "" {
			text += "switch_delayed_after = \"" + w.delay + "\"\n"
		}
		set, rep := reg.Parse(map[settings.File][]byte{settings.HostFile: []byte(text)})
		if set == nil {
			return fmt.Errorf("settings: %v", rep.Problems)
		}
		c.SettingsFiles().Replace(set)
	}
	for _, f := range c.Facts().Folders() {
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), w.busy[f]))
	}
	return c.Tx(func(tx *store.Tx) error {
		if !w.noInst {
			iv := w.installV
			if iv == "" {
				iv = oldV
			}
			if _, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps VALUES (?, ?, 0)`, sysservice.ClaudeRow,
				`{"version":"`+iv+`","sha256":"`+sum(content(iv))+`","channel":"latest"}`); err != nil {
				return err
			}
		}
		if !w.checked.IsZero() {
			if _, err := tx.Exec(`INSERT INTO versions_checks (kind, name, channel, in_use, last_check_at, last_success_at, last_outcome, last_found)
				VALUES ('claude', 'claude', 'latest', ?, ?, ?, 'up_to_date', ?)`, w.installV, w.checked.UnixMilli(), w.checked.UnixMilli(), w.installV); err != nil {
				return err
			}
		}
		for _, r := range w.rows {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO versions_items (kind, name, version, state, reason, sha256, verified_at, ran_here)
				SELECT 'claude', 'claude', * FROM (VALUES ` + r + `)`); err != nil {
				return err
			}
		}
		return nil
	})
}

// remove takes a folder out of the world's folder list.
func (w *world) remove(f string) {
	w.list = slices.DeleteFunc(w.list, func(x string) bool { return x == f })
	w.c.Publish(facts.RemoveFolder(f))
}

// says has the online verdict on the folder's present run be v.
func (w *world) says(f string, v facts.Verdict) {
	v.Run = w.runs[f]
	w.c.Publish(facts.SetOnline(ipc.Folder(f), v))
}

// online has the folder's service come online on the run it has.
func (e *env) online(f string) {
	e.w.says(f, facts.Verdict{State: "online"})
	e.Settle()
}

func (w *world) setBusy(f string, b bool) {
	w.busy[f] = b
	w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), b))
}

// plant writes a version's executable into the data location.
func plant(t testing.TB, l layout.Layout, v string, b []byte) {
	t.Helper()
	exe := l.ClaudeExe(v)
	if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

// env is one warden with the module over the world, a release site and a
// stand-in Claude Code that verifies the version asked for.
type env struct {
	*coretest.Harness
	w    *world
	site *fakerelease.ClaudeSite
	m    *Part
}

// alone is the module of the versions with this part of it only.
type alone struct{ *Part }

func (alone) Name() string { return items.Module }
func (a alone) Declare(d *decl.Decl) {
	d.Op(decl.Op{Name: asked.OpUpdate, Kind: decl.Action, Unattended: true, Args: struct{}{}, Reply: asked.Program{}, Doc: "Update."})
	d.Tool(decl.Tool{Name: asked.ToolUpdate, Op: asked.OpUpdate, Alone: "the module has it", Confirm: decl.NoConfirm, Group: "update", Description: "Update.", Schema: json.RawMessage(`{"type":"object","properties":{}}`)})
	d.Noun("update", "Updating.")
	items.Declare(d)
	a.Part.Declare(d)
}
func (a alone) Start(c core.Core) error {
	c.On(core.OnNotify(core.NotifySweep, core.Act, func(any) {
		a.Sweep(func() bool {
			s, now := a.Shelf()
			if now {
				kept.Sweep(c, s)
			}
			return now
		})
	}))
	c.Handle(asked.OpUpdate, func(call *core.Call) {
		p := a.Update(asked.By(c, call))
		call.Reply(answered{p.Text, p.Checking})
	})
	return a.Part.Start(c, items.Of(items.Claude, c.Log()))
}

type setup struct {
	folders []string
	before  func(layout.Layout)
	world   func(*world)
	claude  func(c core.Core, exe string) (claudecli.Claude, error)
	needs   func(*settings.Set) []claudecheck.Need // nil: what nestbox itself needs
	after   core.Module                            // a module started after this one
	laptop  bool                                   // the host's clock is one whose host can sleep
}

func newEnv(t *testing.T, s setup) *env {
	t.Helper()
	e := &env{w: newWorld(), site: fakerelease.NewClaude(t)}
	if s.world != nil {
		s.world(e.w)
	}
	verify := s.claude
	if verify == nil {
		verify = func(_ core.Core, exe string) (claudecli.Claude, error) {
			f := coretest.NewFakeClaude(filepath.Base(filepath.Dir(exe)))
			return f, nil
		}
	}
	if s.needs == nil {
		s.needs = func(*settings.Set) []claudecheck.Need { return claudecheck.Always() }
	}
	e.m = New(WithNeeds(s.needs), WithDist(func(c core.Core) (download.Dist, error) {
		return download.New(e.site.Config(t, c.Layout(), platform, c.Clock(), c.Log()))
	}), WithClaude(verify))
	if s.folders == nil {
		s.folders = []string{"a", "b"}
	}
	folders := s.folders
	if e.w.list != nil {
		e.w.list = append([]string{core.EntryFolder}, s.folders...)
		folders = nil
	}
	mods := []core.Module{e.w, alone{e.m}}
	if s.after != nil {
		mods = append(mods, s.after)
	}
	e.Harness = coretest.New(t, coretest.Options{Folders: folders, HostClock: s.laptop, Before: func(l layout.Layout) {
		plant(t, l, oldV, content(oldV))
		if s.before != nil {
			s.before(l)
		}
	}}, mods...)
	e.Keeper.Hello()
	e.Settle()
	return e
}

// publish puts a new version on the site's latest channel.
func (e *env) publish(v string) {
	e.site.AddVersion(e.T, v, platform, content(v))
	e.site.SetChannel("latest", v)
}

func (e *env) updateNow() {
	e.T.Helper()
	if r := e.Call(coretest.Terminal(), true, asked.OpUpdate, nil); !r.OK {
		e.T.Fatalf("update now: %+v", r.Error)
	}
}

// byItself has the periodic check look now: a version that it finds is taken by itself,
// each service once it is idle.
func (e *env) byItself() {
	e.m.check(false)
	e.Settle()
}

// exeOf is the executable the keeper holds for the folder.
func (e *env) exeOf(folder string) string {
	specs, _, _ := e.Keeper.State()
	return specs[ipc.Folder(folder)].Exe
}

func (e *env) versionState(v string) string {
	s := "none"
	_ = e.w.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT state FROM versions_items WHERE kind = 'claude' AND version = ?`, v).Scan(&s)
	})
	return s
}

type claudecliClaude = claudecli.Claude

// standIn is the stand-in Claude Code reporting version v, run through
// claudecli as a real executable would be.
func standIn(t *testing.T, c core.Core, v string) (claudecli.Claude, error) {
	exe, env := fakeclaude.Setup(t, fakeclaude.Control{Version: v,
		Auth: map[string]any{"loggedIn": true, "authMethod": "claude.ai"}})
	return claudecli.New(exe, env, c.Clock(), c.Log())
}

// answered is what the update that was asked for answers.
type answered struct {
	Text     string `json:"text"`
	Checking bool   `json:"checking"`
}
