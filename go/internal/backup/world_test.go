package backup_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/backup"
	"nestbox/internal/core"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/store"
)

// world stands in for what the backup module meets: the sessions'
// records, the folders' names and paths and the host's names, given
// through the readers their modules contribute to the core.
type world struct {
	jobs     coretest.Jobs // those of the other modules
	t        *testing.T
	c        core.Core
	sessions []records.SessionRecord
	folders  records.FolderRecords
	readErr  error  // when set, reading the sessions fails
	listErr  error  // when set, reading the folders fails
	blocks   []bool // each change of whether a restart is held back
}

func (w *world) Name() string       { return "world" }
func (w *world) Declare(*decl.Decl) {}
func (w *world) Start(c core.Core) error {
	w.c = c
	w.jobs.Switches = true
	_ = w.jobs.Start(c)
	c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) {
		if w.readErr != nil {
			return nil, w.readErr
		}
		return slices.Clone(w.sessions), nil
	}))
	c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
		return records.FolderRecords{Known: slices.Clone(w.folders.Known), HostNames: slices.Clone(w.folders.HostNames)}, w.listErr
	}))
	c.On(core.OnNotify(jobs.Notify, core.Observe, func(any) { w.blocks = append(w.blocks, core.JobRuns(c, jobs.Backup)) }))
	_, _ = c.SettingsFiles().Reload()
	return nil
}

// newWorld starts a warden over the backup module and the world, on a data
// location whose home holds the destination and the folders.
func newWorld(t *testing.T, opts ...backup.Option) (*world, *coretest.Harness) {
	t.Helper()
	w := &world{t: t}
	h := coretest.New(t, coretest.Options{Folders: []string{}}, w, backup.New(opts...))
	return w, h
}

// settings writes host.toml (and folders.toml when given) and reloads them.
func (w *world) settings(h *coretest.Harness, host, folders string) {
	w.t.Helper()
	write(w.t, h.Layout.HostSettings(), "schema = 2\n"+host)
	if folders != "" {
		write(w.t, h.Layout.FolderSettings(), "schema = 2\n"+folders)
	}
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		w.t.Fatal(err)
	}
	w.c.Notify(core.NotifySettings, nil)
	h.Settle()
}

// folder records a folder's short name and path, as the folders module does.
func (w *world) folder(short, path string) {
	w.folders.Known = append(w.folders.Known, records.KnownFolder{Short: short, Path: path})
}

// session records a session, as the sessions module does.
func (w *world) session(id, address, folder, title, state, transcript string, at time.Time) {
	w.sessions = append(w.sessions, records.SessionRecord{ID: id, LocalID: id, Address: address, Folder: folder,
		Title: title, Kind: "service", State: state, Active: state == "active", Transcript: transcript,
		Created: at, Updated: at})
}

// transcript writes a session's transcript in the folder's project folder.
func transcript(t *testing.T, h *coretest.Harness, folderPath, id, text string) string {
	t.Helper()
	p := filepath.Join(h.Layout.ClaudeProjectDir(folderPath), id+".jsonl")
	write(t, p, text)
	return p
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// dest makes a destination folder in the harness's home.
func dest(t *testing.T, h *coretest.Harness) string {
	t.Helper()
	d := filepath.Join(h.Layout.Home, "backups")
	must(t, os.MkdirAll(d, 0o700))
	return d
}

func state(t *testing.T, h *coretest.Harness) backup.StateReply {
	t.Helper()
	r := h.Call(coretest.Other(), false, backup.OpBackup, nil)
	if !r.OK {
		t.Fatalf("backup state: %+v", r.Error)
	}
	var s backup.StateReply
	h.Decode(r, &s)
	return s
}

func failure(t *testing.T, r api.Response) *api.Error {
	t.Helper()
	if r.OK || r.Error == nil {
		t.Fatalf("the call succeeded: %s", r.Data)
	}
	return r.Error
}

// destination is where the backups go, as the status says.
func (w *world) destination() any {
	w.t.Helper()
	return w.c.Status().Host["backup.destination"].Value
}

// runDirs lists the run folders under the destination for the host.
func runDirs(t *testing.T, d string) []string {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Join(d, "box"))
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// localClock is a time of day "HH:MM" d after the harness's clock, in the
// host's zone.
func localClock(h *coretest.Harness, d time.Duration) string {
	return h.Clock.Now().Add(d).In(time.Local).Format("15:04")
}
