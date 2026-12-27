package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudetext"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// Claude Code's global file holds two values install writes in advance: the
// Remote Control consent, which is otherwise asked once per account in a
// terminal, and the trust of the entry's working folder, which a service
// otherwise asks for when it starts. Both are written only when absent; the
// record of each says whether install wrote it and whether it was absent
// before, so that uninstall takes back only what install wrote by itself.
const (
	consentKey = claudetext.ConsentKey
	trustField = "hasTrustDialogAccepted"
)

// Names of the rows that record what install wrote into files of Claude Code.
const (
	rowWritten       = "written:"
	writtenConsent   = rowWritten + "remote_consent"
	writtenEntryTrst = rowWritten + "entry_trust"
)

// The two ways a value came to be written.
const (
	byInstall   = "install"   // written fully automatically
	byConfirmed = "confirmed" // written because the user accepted it
)

// writtenRecord is the value of a "written:" row.
type writtenRecord struct {
	File string `json:"file"`
	// Path is the key path in the file, one element for each level (a trust
	// key is one element, whatever dots and slashes it holds).
	Path []string `json:"path"`
	// Wrote: install wrote the value (false: it was there already).
	Wrote bool `json:"wrote"`
	// AbsentBefore: the key was not in the file before install wrote it.
	AbsentBefore bool `json:"absent_before"`
	// By is byInstall or byConfirmed; only the first is ever taken back.
	By string `json:"by"`
}

// takenBack says whether uninstall takes the value back: only what install
// wrote fully automatically and was absent before; never what the user asked
// for or confirmed, and never what was there before.
func (w writtenRecord) takenBack() bool { return w.By == byInstall && w.Wrote && w.AbsentBefore }

// claudeFile is a JSON file of Claude Code that install writes one key of,
// through ccsettings so that the file's other keys, its order and its
// formatting stay and Claude Code's own writes are not lost.
type claudeFile struct {
	st   *state
	path string
}

func (f claudeFile) file() ccsettings.File {
	return ccsettings.File{Scope: ccsettings.User, Path: f.path}
}

// get reads the value at a key path.
func (f claudeFile) get(p ccsettings.Path) (ccsettings.Value, error) {
	c, err := ccsettings.Read(f.file())
	if err != nil {
		return ccsettings.Value{}, err
	}
	return c.Get(p)
}

// change plans and carries out one change of the file; a change that would
// leave it as it is is done.
func (f claudeFile) change(ctx context.Context, ch ccsettings.Change) error {
	c, err := ccsettings.Read(f.file())
	if err != nil {
		return err
	}
	if !c.Exists {
		if err := os.MkdirAll(filepath.Dir(f.path), layout.DirMode); err != nil {
			return err
		}
		if err := fsx.WriteFile(f.path, []byte("{}\n"), layout.FileMode); err != nil {
			return err
		}
		if c, err = ccsettings.Read(f.file()); err != nil {
			return err
		}
	}
	w, err := ccsettings.Plan(c, ch)
	if errors.Is(err, ccsettings.ErrNoChange) {
		return nil
	}
	if err != nil {
		return err
	}
	return ccsettings.Apply(ctx, f.st.cfg.Clock, f.st.cfg.Log, w)
}

func isTrue(v ccsettings.Value) bool { return v.Present && string(v.Raw) == "true" }

func (st *state) global() claudeFile { return claudeFile{st: st, path: st.cfg.Layout.GlobalConfig()} }

func trustPath(key string) ccsettings.Path {
	return ccsettings.Path{"projects", key, trustField}
}

// recordWritten stores a "written:" row.
func (st *state) recordWritten(ctx context.Context, row string, w writtenRecord) error {
	b, _ := json.Marshal(w)
	return st.rec.put(ctx, row, string(b))
}

// readWritten reads a "written:" row; ok is false when there is none.
func (st *state) readWritten(ctx context.Context, row string) (w writtenRecord, ok bool, err error) {
	v, ok, err := st.rec.get(ctx, row)
	if err != nil || !ok {
		return w, false, err
	}
	if err := json.Unmarshal([]byte(v), &w); err != nil {
		return w, false, fmt.Errorf("the record %s is damaged: %w", row, err)
	}
	return w, true, nil
}

// writeAbsent makes the value at path true in the global file when it is not
// true there, and records what was done. A row that exists already keeps its
// "absent before": a value install wrote earlier and that is gone now is
// written again as the same automatic write.
func (st *state) writeAbsent(ctx context.Context, row string, path ccsettings.Path) error {
	g := st.global()
	cur, err := g.get(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", g.path, err)
	}
	old, had, err := st.readWritten(ctx, row)
	if err != nil {
		return err
	}
	if isTrue(cur) {
		if had {
			return nil // as recorded: written by install, or there before
		}
		return st.recordWritten(ctx, row, writtenRecord{File: g.path, Path: path, By: byInstall})
	}
	// Not true now: absent, or there with another value. Only an absent key
	// counts as written by install; another value is overwritten and then
	// belongs to nobody to take back.
	rec := writtenRecord{File: g.path, Path: path, Wrote: true, AbsentBefore: !cur.Present, By: byInstall}
	if had {
		rec.AbsentBefore = old.AbsentBefore
	}
	if err := g.change(ctx, ccsettings.Change{Path: path, Op: ccsettings.OpSet, Value: []byte("true")}); err != nil {
		return fmt.Errorf("writing %s in %s: %w", path, g.path, err)
	}
	return st.recordWritten(ctx, row, rec)
}

// runAnswers writes the Remote Control consent and the trust of the entry's
// working folder, which the services would otherwise ask for.
func runAnswers(ctx context.Context, st *state) error {
	entry := st.cfg.Layout.Entry
	if err := fsx.EnsureDir(entry); err != nil {
		return fmt.Errorf("creating the entry's working folder %s: %w", entry, err)
	}
	if err := st.writeAbsent(ctx, writtenConsent, ccsettings.Path{consentKey}); err != nil {
		return err
	}
	key, err := st.entryTrust(ctx, entry)
	if err != nil {
		return fmt.Errorf("the trust key of %s: %w", entry, err)
	}
	return st.writeAbsent(ctx, writtenEntryTrst, trustPath(key))
}

// entryTrust is where Claude Code records its trust in the entry's folder, as
// Claude Code says; without an answer its documented rule decides.
func (st *state) entryTrust(ctx context.Context, entry string) (key string, err error) {
	if key, err = fsx.TrustKey(entry); err != nil {
		return "", err
	}
	if st.claudeExe != "" {
		c, err := st.cfg.Claude(st.claudeExe, append(st.cfg.claudeEnv(), "DISABLE_TELEMETRY=1"))
		if q, ok := c.(interface {
			WorkspaceTrust(ctx context.Context, dir string) (claudetext.Trust, error)
		}); ok && err == nil {
			t, err := q.WorkspaceTrust(ctx, entry)
			if err == nil {
				// Nobody is told of the entry's trust, so a place that takes
				// in more than the documented one is not taken.
				if root, err := fsx.RealPath(t.Root); err == nil && fsx.Holds(key, root) {
					key = root
				}
				return key, nil
			}
			st.cfg.Log.Info("setup.trust", "Claude Code gave no usable answer where a folder's trust is recorded; its documented rule is followed",
				"detail", err.Error())
		}
	}
	return key, nil
}

// takeBack removes the value a "written:" row names when the record says
// uninstall takes it back and it is still there. It returns a line saying
// what was done, or "" when nothing was.
func (st *state) takeBack(ctx context.Context, row, what string) (string, error) {
	w, ok, err := st.readWritten(ctx, row)
	if err != nil || !ok || !w.takenBack() {
		return "", err
	}
	p := ccsettings.Path(w.Path)
	g := claudeFile{st: st, path: w.File}
	cur, err := g.get(p)
	if err != nil {
		return "", err
	}
	if !isTrue(cur) {
		return "", nil
	}
	if err := g.change(ctx, ccsettings.Change{Path: p, Op: ccsettings.OpRemove}); err != nil {
		return "", err
	}
	return "Took back " + what + " in " + w.File, nil
}
