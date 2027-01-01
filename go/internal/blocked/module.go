// Package blocked is the feature module that keeps the content of inputs
// nestbox refused, lists it, lets the user read and delete it, and keeps it
// within its caps.
//
// The content is stored one file per item under secrets/blocked/, where the
// file tools' deny rules and the sandbox keep sessions out; the database
// holds only the facts of the item (who, to whom, when, why, how large) and
// the file's name. Content never goes to the database, events, logs or
// backups. The module is the one that answers core.Keep; the inbox's write
// path calls it and is never held up by it.
package blocked

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/store"
)

// Reasons an item could not be kept (KeptRef.NotRecorded).
const (
	notRecordedWrite = "write_failed"
	notRecordedDB    = "db_write"
)

// Module is the blocked module.
type Module struct {
	c core.Core
	// held is what is kept; the rows are added up once, and followed from then on.
	held held
	// newest is the last item that was kept, which the total cap leaves.
	newest string
	// trimming: the oldest are being deleted for the total cap, capped of them so far;
	// sweeping: a sweep of the items goes on.
	trimming, sweeping bool
	capped             int
	// lastCap is when the event of the total cap was last recorded; zero
	// before the first. It lives in memory: a restarted warden may record the
	// event once more, which costs one more line of a record-only event.
	lastCap time.Time
}

// New returns the module.
func New() *Module { return &Module{} }

// Name is the module's name.
func (*Module) Name() string { return Name }

// fileEntry is the content of an item's file.
type fileEntry struct {
	ID           string    `json:"id"`
	Fact         string    `json:"fact,omitempty"`
	Kind         string    `json:"kind"`
	Sender       string    `json:"sender"`
	Target       string    `json:"target"`
	Time         time.Time `json:"time"`
	Reason       string    `json:"reason"`
	OriginalSize int       `json:"original_size"`
	Truncated    bool      `json:"truncated"`
	Content      string    `json:"content"`
}

// Start registers the handlers, the sink of refused content and the sweep.
func (m *Module) Start(c core.Core) error {
	m.c = c
	c.Handle(OpList, m.listOp)
	c.Handle(OpRead, m.readOp)
	c.Changes().Register(change.Kind{Name: KindDelete, Plan: m.planDelete, Apply: m.applyDelete, Outcome: deletedOutcome})
	c.Contribute(core.KeepPart(m.keep))
	c.Contribute(core.StatusPart(m.statusPart))
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweep))
	c.On(core.OnNotify(core.NotifyReadRefused, core.Observe, m.readRefused))
	return nil
}

func (m *Module) dir() string { return m.c.Layout().SecretsBlocked() }

func (m *Module) path(r row) string { return filepath.Join(m.dir(), r.File) }

// newID makes an id that no kept item has.
func newID(tx *store.Tx) (string, error) {
	for {
		b := make([]byte, idBytes)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		id := idPrefix + hex.EncodeToString(b)
		_, found, err := findRow(tx, id)
		if err != nil || !found {
			return id, err
		}
	}
}

// keep is the sink: it writes the item's file and row and answers with the
// id, or says why nothing was kept. It never fails its caller.
func (m *Module) keep(r core.Refused) core.KeptRef {
	at := r.Time
	if at.IsZero() {
		at = m.c.Now()
	}
	content, truncated := r.Content, false
	if cap := keyMaxEntryKB.Get(m.c.Settings()); !cap.Off && len(content) > cap.V*bytesPerKB {
		n := cap.V * bytesPerKB
		for n > 0 && !utf8.RuneStart(content[n]) {
			n--
		}
		content, truncated = content[:n], true
	}
	// The transaction always commits: when the caller has one this joins it,
	// and a failure here must not undo the caller's refusal.
	kept := core.KeptRef{NotRecorded: notRecordedDB}
	_ = m.c.Tx(func(tx *store.Tx) error {
		kept = m.write(tx, r, at, content, truncated)
		return nil
	})
	if kept.NotRecorded != "" {
		m.c.Log().Warn("blocked.keep", kept.NotRecorded, "refused content could not be kept")
	}
	return kept
}

// write stores one item: its file, then its row; the total cap follows.
func (m *Module) write(tx *store.Tx, r core.Refused, at time.Time, content []byte, truncated bool) core.KeptRef {
	if err := m.addUp(tx); err != nil {
		return core.KeptRef{NotRecorded: notRecordedDB}
	}
	id, err := newID(tx)
	if err != nil {
		return core.KeptRef{NotRecorded: notRecordedDB}
	}
	data, err := json.Marshal(fileEntry{ID: id, Kind: r.Kind, Sender: r.Sender, Target: r.Target, Time: at.UTC(),
		Reason: r.Reason, OriginalSize: len(r.Content), Truncated: truncated, Content: string(content)})
	if err != nil {
		return core.KeptRef{NotRecorded: notRecordedWrite}
	}
	if err := os.MkdirAll(m.dir(), 0o700); err != nil {
		return core.KeptRef{NotRecorded: notRecordedWrite}
	}
	e := row{ID: id, Kind: r.Kind, Sender: r.Sender, Target: r.Target, Reason: r.Reason, At: at, Size: len(r.Content),
		Truncated: truncated, Bytes: len(data), File: id + ".json"}
	if err := fsx.WriteFile(m.path(e), data, 0o600); err != nil {
		return core.KeptRef{NotRecorded: notRecordedWrite}
	}
	if err := insertRow(tx, e); err != nil {
		_ = os.Remove(m.path(e))
		return core.KeptRef{NotRecorded: notRecordedDB}
	}
	tx.AfterCommit(func() {
		m.held.count, m.held.bytes, m.newest = m.held.count+1, m.held.bytes+e.Bytes, id
		m.trim()
	})
	return core.KeptRef{ID: id}
}

// remove deletes an item's row and file.
func (m *Module) remove(tx *store.Tx, r row) error {
	if err := deleteRow(tx, r.ID); err != nil {
		return err
	}
	tx.AfterCommit(func() { m.gone([]dropped{{r.File, r.Bytes}}) })
	return nil
}

// readRefused records a read of kept content that came from where a read
// may not: not a terminal command with a real terminal.
func (m *Module) readRefused(data any) {
	d, ok := data.(core.ReadRefused)
	if !ok || d.Op != OpRead {
		return
	}
	var a IDArgs
	_ = json.Unmarshal(d.Args, &a)
	m.c.Emit(codeAccessRefused, events.Occurrence{
		Folder: d.Caller.Folder,
		Fields: map[string]string{"id": a.ID, "caller": d.Caller.Class.String()}})
}
