package folders

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// fileWorkTimeout bounds one worker that reads or writes a file shared with
// Claude Code.
const fileWorkTimeout = 30 * time.Second

// trustField is the one value nestbox writes in Claude Code's global file:
// projects[<key>].hasTrustDialogAccepted.
const trustField = "hasTrustDialogAccepted"

// globalFile is Claude Code's global state file, which Claude Code also
// writes.
type globalFile struct {
	path string
	clk  clock.Clock
	log  *logx.Logger
}

func (g globalFile) file() ccsettings.File {
	return ccsettings.File{Scope: ccsettings.User, Path: g.path}
}

func trustPath(key string) ccsettings.Path { return ccsettings.Path{"projects", key, trustField} }

// trusted reports whether the key is recorded as trusted.
func (g globalFile) trusted(key string) (bool, error) {
	c, err := ccsettings.Read(g.file())
	if err != nil {
		return false, err
	}
	v, err := c.Get(trustPath(key))
	if err != nil {
		return false, err
	}
	return v.Present && strings.TrimSpace(string(v.Raw)) == "true", nil
}

// write plans one change of the trust value and carries it out by the shared
// file rule: only that value changes and everything else in the file stays.
func (g globalFile) write(ctx context.Context, ch ccsettings.Change) error {
	c, err := ccsettings.Read(g.file())
	if err != nil {
		return err
	}
	if !c.Exists {
		// Claude Code's own file is private to the user; a file nestbox has
		// to create is too.
		if err := os.MkdirAll(filepath.Dir(g.path), layout.DirMode); err != nil {
			return err
		}
		if err := fsx.WriteFile(g.path, []byte("{}\n"), layout.FileMode); err != nil {
			return err
		}
		if c, err = ccsettings.Read(g.file()); err != nil {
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
	return ccsettings.Apply(ctx, g.clk, g.log, w)
}

// grant records the key as trusted.
func (g globalFile) grant(ctx context.Context, key string) error {
	return g.write(ctx, ccsettings.Change{Path: trustPath(key), Op: ccsettings.OpSet, Value: []byte("true")})
}

// revoke takes the trust value away, so Claude Code asks again; the rest of
// the project's entry is Claude Code's own and stays.
func (g globalFile) revoke(ctx context.Context, key string) error {
	return g.write(ctx, ccsettings.Change{Path: trustPath(key), Op: ccsettings.OpRemove})
}

func (m *Module) global() globalFile {
	return globalFile{path: m.c.Layout().GlobalConfig(), clk: m.opts.clock, log: m.c.Log()}
}

// coversHome reports whether a trust key is the home directory or lies above
// it.
func coversHome(key, home string) bool {
	return key == home || strings.HasPrefix(home, strings.TrimSuffix(key, "/")+"/")
}

// worker runs fn off the loop on the warden's workers; done runs in the loop
// with its result.
func worker[T any](c core.Core, name string, fn func(context.Context) (T, error), done func(T, error)) {
	core.Go(c, name, fileWorkTimeout, struct{}{}, func(ctx context.Context, _ struct{}) (T, error) { return fn(ctx) }, done)
}

// trustFor records, then writes, the trust of a listed folder under key. The
// key's row says whether the key was there before nestbox wrote it; a key
// that is trusted already is not written. done gets nil when both hops are
// finished.
// Where Claude Code itself said that it trusts the folder (already), as one
// above it does, nothing is written either.
func (m *Module) trustFor(short, key string, already bool, done func(error)) {
	g := m.global()
	worker(m.c, "trust_read", func(context.Context) (bool, error) {
		was, err := g.trusted(key)
		return was || already, err
	}, func(was bool, err error) {
		if err != nil {
			done(err)
			return
		}
		err = m.c.Tx(func(tx txn) error {
			row, ok, err := getTrust(tx, key)
			if err != nil {
				return err
			}
			if !ok {
				row = trustRow{Key: key, Predates: was, Since: m.c.Now(), CoversHome: coversHome(key, m.home())}
			}
			if !contains(row.Folders, short) {
				row.Folders = append(row.Folders, short)
			}
			if row.RevokeFailed {
				row.RevokeFailed = false
				m.c.Resolve(codeTrustRevokeFailed, "", key)
			}
			return putTrust(tx, row)
		})
		if err != nil {
			done(err)
			return
		}
		if was {
			done(nil)
			return
		}
		worker(m.c, "trust_write", func(ctx context.Context) (struct{}, error) { return struct{}{}, g.grant(ctx, key) },
			func(_ struct{}, err error) { done(err) })
	})
}

// revokeFor takes a removed folder out of its key's row and, when nestbox
// wrote the key and no other listed folder uses it, revokes it. A revoke that
// fails does not stop the removal: the key stays recorded, an event says so,
// and each warden start tries again. done gets what became of the trust.
func (m *Module) revokeFor(short string, done func(outcome string)) {
	var row trustRow
	var have bool
	err := m.c.Tx(func(tx txn) error {
		var err error
		row, have, err = trustOf(tx, short)
		if err != nil || !have {
			return err
		}
		row.Folders = remove(row.Folders, short)
		return putTrust(tx, row)
	})
	switch {
	case err != nil:
		m.c.Log().WarnErr("folders.trust", logx.Code(err, "db_write"), "a folder's trust record could not be read", "folder", short)
		done(trustUnknown)
	case !have:
		done(trustNone)
	case len(row.Folders) > 0:
		done(trustShared)
	case row.Predates:
		m.forgetTrust(row.Key)
		done(trustKept)
	default:
		m.revokeKey(row, short, done)
	}
}

// Outcomes of a removed folder's trust.
const (
	trustNone    = "no trust key of nestbox's was recorded for it"
	trustUnknown = "its trust record could not be read"
	trustShared  = "its trust key stays, because another listed folder uses it"
	trustKept    = "its trust key was there before nestbox added the folder, so it stays"
	trustRevoked = "its trust key was revoked"
	trustFailed  = "its trust key could not be revoked now; nestbox tries again at each start"
)

func (m *Module) forgetTrust(key string) {
	_ = m.c.Tx(func(tx txn) error { return dropTrust(tx, key) })
}

// revokeKey revokes a key nestbox wrote and nobody uses.
func (m *Module) revokeKey(row trustRow, folder string, done func(outcome string)) {
	g := m.global()
	worker(m.c, "trust_revoke", func(ctx context.Context) (struct{}, error) { return struct{}{}, g.revoke(ctx, row.Key) },
		func(_ struct{}, err error) {
			if err == nil {
				m.forgetTrust(row.Key)
				m.c.Resolve(codeTrustRevokeFailed, "", row.Key)
				done(trustRevoked)
				return
			}
			m.c.Log().WarnErr("folders.trust", logx.Code(err, "trust_revoke_failed"), "a trust key could not be revoked",
				"key", row.Key)
			row.RevokeFailed = true
			_ = m.c.Tx(func(tx txn) error { return putTrust(tx, row) })
			m.c.Emit(codeTrustRevokeFailed, eventOf(folder, row.Key, g.path, err))
			done(trustFailed)
		})
}

// retryRevokes runs at warden start: each key whose revoke failed is revoked
// now, left alone when a listed folder uses it again, or dropped when its
// event was acknowledged.
func (m *Module) retryRevokes() {
	var rows []trustRow
	if err := m.c.Tx(func(tx txn) error {
		var err error
		rows, err = failedRevokes(tx)
		return err
	}); err != nil {
		m.c.Log().WarnErr("folders.trust", logx.Code(err, "db_read"), "the keys to revoke could not be read")
		return
	}
	open := map[string]bool{}
	if evs, err := m.c.Events().Open(context.Background()); err == nil {
		for _, e := range evs {
			if e.Code == codeTrustRevokeFailed.Name() {
				open[e.Key] = true
			}
		}
	}
	for _, row := range rows {
		switch {
		case len(row.Folders) > 0:
			row.RevokeFailed = false
			_ = m.c.Tx(func(tx txn) error { return putTrust(tx, row) })
			m.c.Resolve(codeTrustRevokeFailed, "", row.Key)
		case !open[row.Key]:
			m.forgetTrust(row.Key) // acknowledged: left as it is
		default:
			m.revokeKey(row, "", func(string) {})
		}
	}
}
