package online

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

func (m *Module) state(folder string) *folderState {
	s := m.f[folder]
	if s == nil {
		s = &folderState{}
		m.f[folder] = s
		m.adoptHold(folder, s)
	}
	return s
}

// adoptHold takes up a hold of this module that an earlier warden placed: the
// core keeps it, the cause and the trial start timer are the module's own
// memory. The folder gets a trial start soon, and a variable's hold is
// re-read at once.
func (m *Module) adoptHold(folder string, s *folderState) {
	for _, h := range m.c.Services().Holds(ipc.Folder(folder)) {
		// A hold while the network is gone needs no person: the probe ends it.
		if h.Module == Name && h.Reason != reasonUnreachable {
			s.needs, s.trialAt = h.Reason, m.c.Now()
			return
		}
	}
}

// adoptDownEvents takes up the folder_down events an earlier warden left
// open, so the folder's return online closes them as it closes its own, and
// keeps folder.new_computer only where its event is still open. The event of a hold
// whose folder was on its trial start then is taken up too: the hold is released for
// that start, so nothing else tells of it.
func (m *Module) adoptDownEvents() {
	open, err := m.c.Events().Open(context.Background())
	if err != nil {
		m.c.Log().WarnErr("online.start", logx.Code(err, "db_read"), "the open events could not be read; a down event an earlier warden opened stays until it is closed by hand")
		return
	}
	newComputer := map[string]bool{}
	for _, e := range open {
		if e.Code == codeFolderDown.Name() && e.Folder != "" {
			m.state(e.Folder).downEmitted = true
		}
		if e.Code == codeFolderNewComputer.Name() {
			newComputer[e.Folder] = true
		}
		if e.Code == events.CodeFolderNeedsAction.Name() && e.Folder != "" && slices.Contains(ownCauses, e.Key) {
			if s := m.state(e.Folder); s.needs == "" {
				s.needs, s.trial = e.Key, true
			}
		}
	}
	// folder.new_computer shows the open event: a mark whose event was
	// acknowledged or closed meanwhile goes.
	for folder, s := range m.f {
		if s.newComputer && !newComputer[folder] {
			s.newComputer = false
			m.save(folder)
		}
	}
}

// onAcknowledged clears folder.new_computer once its event is acknowledged.
func (m *Module) onAcknowledged(data any) {
	a, ok := data.(core.EventAcknowledged)
	if !ok || a.Code != codeFolderNewComputer.Name() || a.Folder == "" {
		return
	}
	if s, ok := m.f[a.Folder]; ok && s.newComputer {
		s.newComputer = false
		m.save(a.Folder)
	}
}

// loadInstall reads the Claude Code version install verified and whether
// setup is complete.
func (m *Module) loadInstall() {
	err := m.c.Tx(func(tx *store.Tx) error {
		var v string
		switch err := tx.QueryRow(`SELECT value FROM setup_steps WHERE name = ?`, sysservice.ClaudeRow).Scan(&v); {
		case err == nil:
			var r struct {
				Version string `json:"version"`
				Exe     string `json:"exe"`
			}
			if json.Unmarshal([]byte(v), &r) == nil {
				m.exe, m.version = r.Exe, r.Version
			}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM setup_steps WHERE name = ?`, sysservice.SetupCompleteRow).Scan(&n); err != nil {
			return err
		}
		m.setupDone = n > 0
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("online.start", logx.Code(err, "db_read"), "install's records could not be read")
	}
}

func (m *Module) load() error {
	return m.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT folder, state, reason, last_restart_at, last_restart_reason, last_restart_by, env_id, seen,
			new_computer, first_enable_done, limited, pending, pending_by, pid, cut_from, organization, account_waits FROM online_runtime`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var folder, state, vreason, reason, by, env, pending, pendingBy, organization string
			var at, seen, cut int64
			var nc, first, limited, pid, waits int
			if err := rows.Scan(&folder, &state, &vreason, &at, &reason, &by, &env, &seen, &nc, &first, &limited, &pending,
				&pendingBy, &pid, &cut, &organization, &waits); err != nil {
				return err
			}
			s := m.state(folder)
			if at > 0 {
				s.lastRestart = restartRecord{At: time.UnixMilli(at).UTC(), Reason: reason, By: by}
			}
			s.envID, s.newComputer = env, nc != 0
			// The verdict itself is judged again; until then status shows the
			// limited mark the last judgement gave.
			s.limited = limited != 0
			s.restored, s.restoredPID = facts.Verdict{State: state, Reason: vreason, Limited: limited != 0}, pid
			s.pending, s.pendingBy = pending, pendingBy
			s.account.recorded, s.account.waits = organization, waits != 0
			if seen > 0 {
				s.seen = time.UnixMilli(seen).UTC()
			}
			if cut > 0 {
				s.restoredCut = time.UnixMilli(cut).UTC()
			}
			if first != 0 {
				m.firstDone = true
			}
		}
		return rows.Err()
	})
}

// restarting says whether a switch of versions has everything stop and start.
func (m *Module) restarting() bool { return m.c.Facts().Restarting() != nil }

// wereOnline are the folders that an earlier warden recorded as online.
func (m *Module) wereOnline() []string {
	var out []string
	for folder, s := range m.f {
		if s.restored.State == StateOnline {
			out = append(out, folder)
		}
	}
	slices.Sort(out)
	return out
}

// save records the folder's runtime row. While a switch of versions has
// everything stop and start, the rows stay as it found them: they say which
// services were online when it began, by which the new version is judged,
// whichever warden asks.
func (m *Module) save(folder string) {
	s := m.state(folder)
	if s.unsaved = m.restarting(); s.unsaved {
		return
	}
	first := 0
	if folder == core.EntryFolder && m.firstDone {
		first = 1
	}
	ms := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.UnixMilli()
	}
	b := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO online_runtime (folder, state, reason, version, last_restart_at, last_restart_reason,
			last_restart_by, env_id, seen, new_computer, first_enable_done, limited, pending, pending_by, pid, cut_from, organization, account_waits)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (folder) DO UPDATE SET state = excluded.state, reason = excluded.reason, version = excluded.version,
			last_restart_at = excluded.last_restart_at, last_restart_reason = excluded.last_restart_reason,
			last_restart_by = excluded.last_restart_by, env_id = excluded.env_id, seen = excluded.seen,
			new_computer = excluded.new_computer, first_enable_done = excluded.first_enable_done,
			limited = excluded.limited, pending = excluded.pending, pending_by = excluded.pending_by, pid = excluded.pid,
			cut_from = excluded.cut_from, organization = excluded.organization, account_waits = excluded.account_waits`,
			folder, s.verdict.State, s.verdict.Reason, m.version, ms(s.lastRestart.At), s.lastRestart.Reason,
			s.lastRestart.By, s.envID, ms(s.seen), b(s.newComputer), first, b(s.limited), s.pending, s.pendingBy, s.pid, ms(s.cutFrom),
			m.c.Facts().StartedUnder(ipc.Folder(folder)), b(s.account.waits))
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("online.save", logx.Code(err, "db_write"), "a folder's online record could not be written",
			"folder", folder)
	}
}
