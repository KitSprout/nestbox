// Package answers writes in advance, into the global file of Claude Code, what its
// services would otherwise ask for, and takes back what install wrote by itself.
package answers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/setup/records"
)

// Claude Code's global file holds two values install writes in advance: the
// Remote Control consent, which is otherwise asked once per account in a
// terminal, and the trust of the entry's working folder, which a service
// otherwise asks for when it starts. Both are written only when absent; the
// record of each says whether install wrote it and whether it was absent
// before, so that uninstall takes back only what install wrote by itself.
const (
	consentKey = claudetext.ConsentKey
	trustField = claudetext.TrustField
)

// Names of the rows that record what install wrote into files of Claude Code.
const (
	RowWritten        = "written:"
	WrittenConsent    = RowWritten + "remote_consent"
	WrittenEntryTrust = RowWritten + "entry_trust"
)

// The two ways a value came to be written.
const (
	ByInstall   = "install"   // written fully automatically
	ByConfirmed = "confirmed" // written because the user accepted it
)

// Record is the value of a "written:" row.
type Record struct {
	File string `json:"file"`
	// Path is the key path in the file, one element for each level (a trust
	// key is one element, whatever dots and slashes it holds).
	Path []string `json:"path"`
	// Wrote: install wrote the value (false: it was there already).
	Wrote bool `json:"wrote"`
	// AbsentBefore: the key was not in the file before install wrote it.
	AbsentBefore bool `json:"absent_before"`
	// By is ByInstall or ByConfirmed; only the first is ever taken back.
	By string `json:"by"`
}

// TakenBack says whether uninstall takes the value back: only what install
// wrote fully automatically and was absent before; never what the user asked
// for or confirmed, and never what was there before.
func (w Record) TakenBack() bool { return w.By == ByInstall && w.Wrote && w.AbsentBefore }

// claudeFile is a JSON file of Claude Code that install writes one key of,
// through ccsettings so that the file's other keys, its order and its
// formatting stay and Claude Code's own writes are not lost.
type claudeFile struct {
	clk  clock.Clock
	log  *logx.Logger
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
	return ccsettings.Apply(ctx, f.clk, f.log, w)
}

func isTrue(v ccsettings.Value) bool { return v.Present && string(v.Raw) == "true" }

// Answers are the values written in advance on one host.
type Answers struct {
	Layout  layout.Layout
	Records records.Table
	Clock   clock.Clock
	Log     *logx.Logger
	// Claude is the verified Claude Code, asked where it records its trust; nil
	// where none is verified yet. An error counts as no answer.
	Claude func() (claudecli.Claude, error)
}

func (a Answers) file(path string) claudeFile {
	return claudeFile{clk: a.Clock, log: a.Log, path: path}
}

func (a Answers) global() claudeFile { return a.file(a.Layout.GlobalConfig()) }

func trustPath(key string) ccsettings.Path {
	return ccsettings.Path{"projects", key, trustField}
}

// record stores a "written:" row.
func (a Answers) record(ctx context.Context, row string, w Record) error {
	b, _ := json.Marshal(w)
	return a.Records.Put(ctx, row, string(b))
}

// Read reads a "written:" row; ok is false when there is none.
func (a Answers) Read(ctx context.Context, row string) (w Record, ok bool, err error) {
	v, ok, err := a.Records.Get(ctx, row)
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
func (a Answers) writeAbsent(ctx context.Context, row string, path ccsettings.Path) error {
	g := a.global()
	cur, err := g.get(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", g.path, err)
	}
	old, had, err := a.Read(ctx, row)
	if err != nil {
		return err
	}
	if isTrue(cur) {
		if had {
			return nil // as recorded: written by install, or there before
		}
		return a.record(ctx, row, Record{File: g.path, Path: path, By: ByInstall})
	}
	// Not true now: absent, or there with another value. Only an absent key
	// counts as written by install; another value is overwritten and then
	// belongs to nobody to take back.
	rec := Record{File: g.path, Path: path, Wrote: true, AbsentBefore: !cur.Present, By: ByInstall}
	if had {
		rec.AbsentBefore = old.AbsentBefore
	}
	if err := g.change(ctx, ccsettings.Change{Path: path, Op: ccsettings.OpSet, Value: []byte("true")}); err != nil {
		return fmt.Errorf("writing %s in %s: %w", path, g.path, err)
	}
	return a.record(ctx, row, rec)
}

// Write writes the Remote Control consent and the trust of the entry's
// working folder, which the services would otherwise ask for.
func (a Answers) Write(ctx context.Context) error {
	entry := a.Layout.Entry
	if err := fsx.EnsureDir(entry); err != nil {
		return fmt.Errorf("creating the entry's working folder %s: %w", entry, err)
	}
	if err := a.writeAbsent(ctx, WrittenConsent, ccsettings.Path{consentKey}); err != nil {
		return err
	}
	key, err := a.entryTrust(ctx, entry)
	if err != nil {
		return fmt.Errorf("the trust key of %s: %w", entry, err)
	}
	return a.writeAbsent(ctx, WrittenEntryTrust, trustPath(key))
}

// entryTrust is where Claude Code records its trust in the entry's folder, as
// Claude Code says; without an answer its documented rule decides.
func (a Answers) entryTrust(ctx context.Context, entry string) (key string, err error) {
	if key, err = fsx.TrustKey(entry); err != nil {
		return "", err
	}
	if a.Claude != nil {
		c, err := a.Claude()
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
			a.Log.Info("setup.trust", "Claude Code gave no usable answer where a folder's trust is recorded; its documented rule is followed",
				"detail", err.Error())
		}
	}
	return key, nil
}

// TakeBack removes the value a "written:" row names when the record says
// uninstall takes it back and it is still there. It returns a line saying
// what was done, or "" when nothing was.
func (a Answers) TakeBack(ctx context.Context, row, what string) (string, error) {
	w, ok, err := a.Read(ctx, row)
	if err != nil || !ok || !w.TakenBack() {
		return "", err
	}
	p := ccsettings.Path(w.Path)
	g := a.file(w.File)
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
