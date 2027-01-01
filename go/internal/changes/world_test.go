package changes_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/changes"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// The keys other modules declare, which the changes module writes: a stand-in
// module declares them here, as the folder list and the launch module do.
var (
	keyPath     = settings.String("folder.path", "", decl.Folder, settings.Required(), settings.Doc("path"))
	keyShort    = settings.String("folder.short", "", decl.Folder, settings.Required(), settings.Doc("short"))
	keyMode     = settings.OptString("folder.permission_mode", decl.Folder, settings.Effect(decl.AtRestart), settings.Doc("mode"))
	keyCapacity = settings.OptInt("folder.capacity", decl.Folder, settings.Effect(decl.AtRestart), settings.Doc("capacity"))
	keyAllSpawn = settings.OptString("defaults.spawn", decl.Host, settings.Effect(decl.AtRestart), settings.Doc("the host default of spawn"))
	keySpawn    = settings.Inherit("folder.spawn", decl.Folder, keyAllSpawn, settings.Doc("spawn"))
	keyEntrySp  = settings.Inherit("entry.spawn", decl.Entry, keyAllSpawn, settings.Doc("the entry's spawn"))
	keyCreate   = settings.Bool("folder.create_session", false, decl.Folder, settings.Effect(decl.AtRestart), settings.Doc("first session"))
	keyFlags    = settings.Strings("folder.service.extra_flags", []string{}, decl.Folder,
		settings.Effect(decl.AtRestart), settings.Doc("flags"))
	keyEntryMode = settings.OptString("entry.permission_mode", decl.Entry, settings.Effect(decl.AtRestart), settings.Doc("entry mode"))
	keyBlackFl   = settings.Strings("blacklist.flags", []string{}, decl.Host, settings.Doc("blacklisted flags"))
	keyInterval  = settings.Duration("usage.interval", "10m", decl.Host, settings.Confirm(decl.AtOnce), settings.Doc("interval"))
	keyRetention = settings.Duration("limits.log_retention", "720h", decl.Host, settings.Confirm(decl.AtOnce), settings.Doc("retention"))
	keyUpdate    = settings.String("update.claude", "auto", decl.Host, settings.OneOf("auto", "off"),
		settings.Confirm(decl.AtOnce), settings.Doc("the Claude Code update mode"))
	keyScope = settings.String("defaults.messaging.scope", "host", decl.Host, settings.OneOf("host", "folder"),
		settings.Confirm(decl.Confirmed), settings.Doc("the host default of the messaging scope"))
	keyFolderScope   = settings.Inherit("folder.messaging.scope", decl.Folder, keyScope, settings.Doc("the messaging scope"))
	keyEntryScope    = settings.Inherit("entry.messaging.scope", decl.Entry, keyScope, settings.Doc("the entry's messaging scope"))
	keyFolderPeer    = settings.String("folder.peer_messages", "request", decl.Folder, settings.Doc("peer messages"))
	keyEntryPeer     = settings.String("entry.peer_messages", "request", decl.Entry, settings.Doc("the entry's peer messages"))
	keyDeliver       = settings.Items("defaults.deliver", []any{}, decl.Host, settings.Confirm(decl.AtOnce), settings.DefaultText("[]"), settings.Doc("the host's list"))
	keyEntryDeliver  = settings.Inherit("entry.deliver", decl.Entry, keyDeliver, settings.Doc("the entry's list"))
	keyFolderDeliver = settings.Inherit("folder.deliver", decl.Folder, keyDeliver, settings.Doc("a folder's list"))
	keyNestboxUpd    = settings.String("update.nestbox", "auto", decl.Host, settings.OneOf("auto", "off"),
		settings.Confirm(decl.AtOnce), settings.Doc("nestbox's own update mode"))
)

// unreadV is the Claude Code version in use at the start: what it can do
// is still being found out. Of every other version it is known.
const unreadV = "2.1.350"

// needs and without are of web's own start options, as the launch module tells them
// for every service.
func needs(set *settings.Set) []claudecheck.Need {
	var out []claudecheck.Need
	if !set.HasFolder("web") {
		return nil
	}
	if m := keyMode.For(set, "web"); m.Set {
		out = append(out, claudecheck.Need{Capability: "permission_mode", Item: m.V, Key: keyMode.Name(), Folder: "web"})
	}
	for _, f := range keyFlags.For(set, "web") { // the entry and another folder need things too
		out = append(out, claudecheck.Need{Capability: "start_options", Item: f, Key: "entry.service.extra_flags"},
			claudecheck.Need{Capability: "start_options", Item: "--of-docs", Key: keyFlags.Name(), Folder: "docs"})
		out = append(out, claudecheck.Need{Capability: "start_options", Item: f, Key: keyFlags.Name(), Folder: "web"})
	}
	return out
}

func without(_ *settings.Set, folder string, lacking []claudecheck.Need) map[string]string {
	if folder != "web" || len(lacking) == 0 {
		return nil
	}
	return map[string]string{keyFlags.Name(): ""}
}

// others stands in for the modules that own those keys; it reads each, and
// writes folders.toml through the core's one write as the folder list does.
type others struct {
	c      core.Core
	listed []string // contents of the add and removal changes it was asked for
	// spec gives each folder a launch spec carrying its capacity, so a
	// changed capacity makes the fake keeper replace the running service.
	spec bool
	// restarts, when set, collects the restarts the core carries out.
	restarts *[]whenidle.Restarting
	// help, when set, is Claude Code's remote-control --help text instead
	// of the stand-in's.
	help string
	// sessions, when set, are the recorded sessions, as the
	// sessions module reads them.
	sessions []records.SessionRecord
	// says, when set, is what the module says of a changed setting.
	says func(key, folder string) string
	// noKey: the status says this build has no release key, as the
	// self-update module says it.
	noKey bool
	// noClaude: no Claude Code is in use yet.
	noClaude bool
	// lacks is a capability that every version but the one at the start is without.
	lacks string
	// starts is whether nestbox starts with the host, as the system service says it.
	starts string
	// known, when set, is the folders' records, as the folders module reads them.
	known []records.KnownFolder
}

func (o *others) Name() string { return "others" }

// keyShowIn stands for the setting of the inbox that names a session.
var keyShowIn = settings.OptString("inbox.notice.show_in", decl.Host, settings.Doc("A session."))

func (o *others) Declare(d *decl.Decl) {
	d.Key(keyPath, keyShort, keyMode, keyCapacity, keyAllSpawn, keySpawn, keyEntrySp, keyCreate, keyFlags, keyEntryMode, keyBlackFl, keyInterval, keyRetention, keyUpdate, keyScope,
		keyFolderScope, keyEntryScope, keyFolderPeer, keyEntryPeer, keyDeliver, keyEntryDeliver, keyFolderDeliver, keyShowIn)
	if o.noKey {
		d.Key(keyNestboxUpd)
	}
}
func (o *others) Start(c core.Core) error {
	o.c = c
	if o.sessions != nil {
		c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) { return o.sessions, nil }))
	}
	if o.known != nil {
		c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
			return records.FolderRecords{Known: o.known}, nil
		}))
	}
	c.Contribute(core.SettingPart(func(key, folder string) string {
		if o.says == nil {
			return ""
		}
		return o.says(key, folder)
	}))
	if o.starts != "" {
		c.Contribute(core.BootReader(func(answer func(string)) {
			c.At(c.Now(), core.Observe, "boot", func() { answer(o.starts) })
		}))
	}
	c.On(core.OnIdle("noop", func(ipc.Service, json.RawMessage) {}))
	if o.noKey {
		c.Contribute(core.StatusPart(func(b *statusdoc.Builder) {
			b.Host("nestbox", &api.NestboxVersions{KindVersions: api.KindVersions{Mode: "off", Outcome: "not_checked", Reason: "no_release_key"}}, "nestbox versions")
		}))
	}
	if o.restarts != nil {
		c.On(core.OnNotify(whenidle.NotifyRestart, core.Observe, func(d any) { *o.restarts = append(*o.restarts, d.(whenidle.Restarting)) }))
	}
	c.Contribute(core.CapabilityReader(func(version, name string) (claudecheck.Finding, bool) {
		if version == "" || version == unreadV {
			return claudecheck.Finding{}, false
		}
		text := o.help
		if text == "" {
			text = fakeclaude.DefaultHelp()
		}
		if name == o.lacks {
			return claudecheck.Finding{Capability: name, Result: claudecheck.No, By: decl.FoundByHelp}, true
		}
		help := claudetext.ParseHelp(text)
		return claudecheck.Finding{Capability: name, Result: claudecheck.Yes, By: decl.FoundByHelp,
			Detail: map[string][]string{"start_options": help.Options(), "permission_mode": help.PermissionModes}[name]}, true
	}))
	if !o.noClaude {
		c.Publish(facts.SetClaudeInUse(unreadV))
	}
	for _, k := range []string{"folder_add", "folder_remove"} {
		c.Changes().Register(change.Kind{Name: k,
			Plan: func(r change.PlanRequest) (change.Plan, error) {
				return change.Plan{Target: k, Targets: []confirm.Target{{File: k + string(r.Content)}}}, nil
			},
			Apply: func(a *change.Applying) { o.listed = append(o.listed, a.Change.Content); a.Done() }})
	}
	for _, f := range []string{core.EntryFolder, "web"} {
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), false))
	}
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		if !o.spec && !d.Comparing {
			return
		}
		d.Exe, d.Cwd = "/c/claude", "/srv/"+folder
		s, mode, spawn := d.Settings, keyMode.For(d.Settings, folder), keySpawn.For(d.Settings, folder)
		if folder == core.EntryFolder {
			mode, spawn = keyEntryMode.Get(s), keyEntrySp.Get(s)
		}
		d.Args = []string{"remote-control"}
		for name, value := range map[string]string{"--permission-mode": mode.V, "--spawn": spawn.V} {
			if value != "" {
				d.Args = append(d.Args, name, value)
			}
		}
		slices.Sort(d.Args[1:]) // a map's order is none
		if keyCreate.For(s, folder) {
			d.Args = append(d.Args, "--create-session-in-dir")
		}
		d.Args = append(append(d.Args, "--capacity", fmt.Sprint(keyCapacity.For(s, folder).V)), keyFlags.For(s, folder)...)
	}))
	return nil
}

// world is a warden with the changes module, a folder web whose path is a
// temporary folder, and the stand-in.
type world struct {
	*coretest.Harness
	o      *others
	plugin *pluginCommands
	web    string
	folder string // folders.toml as written at the start
}

const folders = "schema = 2\n\n[[folder]]\nshort = \"web\"\npath = %q\n"

func newWorld(t *testing.T, host string) *world {
	t.Helper()
	return newWorldWith(t, host, &others{})
}

// newWorldWith is newWorld with the stand-in given.
func newWorldWith(t *testing.T, host string, o *others) *world {
	t.Helper()
	return newWorldAt(t, host, o, time.Time{})
}

// newWorldAt is newWorldWith whose clock starts at start (the harness's own
// start when zero).
func newWorldAt(t *testing.T, host string, o *others, start time.Time) *world {
	t.Helper()
	web := t.TempDir()
	w := &world{o: o, web: web, plugin: &pluginCommands{}}
	w.folder = strings.Replace(folders, "%q", `"`+web+`"`, 1)
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}, Start: start, Before: func(l layout.Layout) {
		writeFile(t, l.FolderSettings(), w.folder)
		if host != "" {
			writeFile(t, l.HostSettings(), host)
		}
	}}, w.o, changes.New(changes.WithNeeds(needs, without), changes.WithManagedDir(filepath.Join(web, "managed")), w.plugin.option()))
	w.Harness = h
	return w
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, _ := os.ReadFile(path)
	return string(b)
}

func (w *world) propose(caller core.Caller, kind string, content any) api.Response {
	b, _ := json.Marshal(content)
	if caller.Class == decl.ToolProcess {
		return w.Tool(caller.Folder, caller.Session, coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: b})
	}
	return w.Call(caller, true, coredecl.OpPropose, change.ProposeArgs{Kind: kind, Content: b})
}

func (w *world) proposed(r api.Response) change.Proposed {
	w.T.Helper()
	if !r.OK {
		w.T.Fatalf("refused: %+v", r.Error)
	}
	var p change.Proposed
	w.Decode(r, &p)
	return p
}

// confirmInEntry confirms a pending change through changes_confirm.
func (w *world) confirmInEntry(p change.Proposed) change.StateReply {
	w.T.Helper()
	r := w.Confirm("cse_e", p.ID)
	if !r.OK {
		w.T.Fatalf("confirm refused: %+v", r.Error)
	}
	var st change.StateReply
	w.Decode(r, &st)
	return st
}

// confirmByCode confirms a change proposed from a terminal with a yes.
func (w *world) confirmByCode(p change.Proposed) change.StateReply {
	w.T.Helper()
	r := w.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID})
	if !r.OK {
		w.T.Fatalf("confirm refused: %+v", r.Error)
	}
	var st change.StateReply
	w.Decode(r, &st)
	return st
}

func (w *world) record(id string) change.RecordReply {
	var rec change.RecordReply
	w.Decode(w.Call(coretest.Other(), false, coredecl.OpShow, change.IDArgs{ID: id}), &rec)
	return rec
}

func (w *world) entry() core.Caller { return coretest.ToolOf(core.EntryFolder, "cse_e") }

var _ = time.Second

func settingsFolders() settings.File { return settings.FoldersFile }

// appendFolder is the edit that lists one more folder.
func appendFolder(short, path string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		return settings.AppendFolder(src, []settings.Field{{Path: "short", Text: `"` + short + `"`},
			{Path: "path", Text: `"` + path + `"`}})
	}
}
