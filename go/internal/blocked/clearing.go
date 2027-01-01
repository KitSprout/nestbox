package blocked

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/events"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// How items are deleted by themselves: for the total cap, once they are past their
// retention, and where a row and its file do not go together. A host can have hundreds of
// thousands of them, so the loop does a few at a time and answers others in between, and
// what is kept is not read again for each one more.

const (
	// slice is how many items are deleted at a time.
	slice = 200
	// page is how many rows are compared with the files at a time.
	page = 2000
)

// held is how many items are kept and the bytes of their files, once added up.
type held struct {
	count, bytes int
	known        bool
}

// dropped is the file of a deleted item.
type dropped struct {
	file  string
	bytes int
}

// addUp adds up what is kept, the first time.
func (m *Module) addUp(tx *store.Tx) error {
	if m.held.known {
		return nil
	}
	count, bytes, err := totals(tx)
	if err == nil {
		m.held = held{count, bytes, true}
	}
	return err
}

// gone follows items whose rows were deleted: their files go too. A file already gone is no
// error, and one that stays goes with the next sweep.
func (m *Module) gone(list []dropped) {
	var failed error
	for _, d := range list {
		m.held.count--
		m.held.bytes -= d.bytes
		if err := os.Remove(filepath.Join(m.dir(), d.file)); err != nil && !errors.Is(err, os.ErrNotExist) {
			failed = err
		}
	}
	if failed != nil {
		m.c.Log().WarnErr("blocked.remove", logx.Code(failed, "file_remove"), "a kept file could not be deleted")
	}
}

// drop deletes the rows that one statement names, and their files.
func (m *Module) drop(delete func(tx *store.Tx) ([]dropped, error)) (n int, err error) {
	var list []dropped
	err = m.c.Tx(func(tx *store.Tx) (err error) {
		if err = m.addUp(tx); err == nil {
			list, err = delete(tx)
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	m.gone(list)
	return len(list), nil
}

// soon runs f once the loop has done what waits.
func (m *Module) soon(name string, f func()) { m.c.At(m.c.Now(), core.Act, name, f) }

// trim deletes the oldest items other than the newest while the files together are over
// blocked.total_mb, and then records the event of the cap, at most once per
// capEventInterval.
func (m *Module) trim() {
	if !m.trimming {
		m.trimSlice()
	}
}

func (m *Module) trimSlice() {
	m.trimming = false
	cap := keyTotalMB.Get(m.c.Settings())
	if over := m.held.bytes - cap.V*bytesPerMB; !cap.Off && over > 0 {
		n, err := m.drop(func(tx *store.Tx) ([]dropped, error) { return dropOldest(tx, m.newest, over, slice) })
		if err != nil {
			m.c.Log().WarnErr("blocked.cap", logx.Code(err, notRecordedDB), "the total cap could not be applied")
		}
		m.capped += n
		if n > 0 && m.held.bytes > cap.V*bytesPerMB {
			m.trimming = true
			m.soon("cap", m.trimSlice)
			return
		}
	}
	n, now := m.capped, m.c.Now()
	m.capped = 0
	if n > 0 && (m.lastCap.IsZero() || now.Sub(m.lastCap) >= capEventInterval) {
		m.lastCap = now
		m.c.Emit(codeCapReached, events.Occurrence{
			Fields: map[string]string{"cap_mb": strconv.Itoa(cap.V), "dropped": strconv.Itoa(n)}})
	}
}

// sweep deletes the items past blocked.retention, then the rows whose file is gone and the
// files no row names, in the pass of the sweep that sent the notification.
func (m *Module) sweep(data any) {
	s, ok := data.(core.Sweep)
	if !ok || m.sweeping {
		return
	}
	m.sweeping = true
	m.sweepOld(s.At)
}

// swept ends a sweep.
func (m *Module) swept(err error) {
	m.sweeping = false
	if err != nil {
		m.c.Log().WarnErr("blocked.sweep", logx.Code(err, "db_write"), "old kept content could not be deleted")
	}
	m.trim()
}

func (m *Module) sweepOld(at time.Time) {
	if ret := keyRetention.Get(m.c.Settings()); !ret.Off {
		n, err := m.drop(func(tx *store.Tx) ([]dropped, error) { return dropBefore(tx, at.Add(-ret.V), slice) })
		if err != nil {
			m.swept(err)
			return
		}
		if n == slice {
			m.soon("sweep", func() { m.sweepOld(at) })
			return
		}
	}
	core.Go(m.c, "files", 0, m.dir(), filesIn, func(files map[string]bool, err error) {
		if err != nil {
			m.swept(err)
			return
		}
		m.sweepRows(files, 0)
	})
}

// filesIn are the items' files in the folder; none where it is not there.
func filesIn(_ context.Context, dir string) (map[string]bool, error) {
	files := map[string]bool{}
	d, err := os.Open(dir)
	if errors.Is(err, os.ErrNotExist) {
		return files, nil
	} else if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	for _, n := range names {
		if strings.HasSuffix(n, ".json") {
			files[n] = true
		}
	}
	return files, err
}

// sweepRows compares the rows after the one numbered after with the files that were there,
// and leaves in files those that no row names. An item can be kept meanwhile.
func (m *Module) sweepRows(files map[string]bool, after int64) {
	next, n := after, 0
	_, err := m.drop(func(tx *store.Tx) (out []dropped, err error) {
		rows, err := rowsAfter(tx, after, page)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			next, n = r.number, n+1
			if files[r.File] {
				delete(files, r.File)
				continue
			}
			if _, err := os.Lstat(m.path(r.row)); !errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err := deleteRow(tx, r.ID); err != nil {
				return nil, err
			}
			out = append(out, dropped{r.File, r.Bytes})
		}
		return out, nil
	})
	switch {
	case err != nil:
		m.swept(err)
	case n == page:
		m.soon("sweep", func() { m.sweepRows(files, next) })
	default:
		m.sweepStray(files)
	}
}

// sweepStray deletes the files that no row names.
func (m *Module) sweepStray(files map[string]bool) {
	n := 0
	for name := range files {
		if n++; n > slice {
			m.soon("sweep", func() { m.sweepStray(files) })
			return
		}
		delete(files, name)
		_ = os.Remove(filepath.Join(m.dir(), name)) // else the next sweep does
	}
	m.swept(nil)
}
