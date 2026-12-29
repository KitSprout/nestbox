package extension

import (
	"maps"
	"slices"
	"sync"

	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// kept stands in for the warden that keeps the rows: by the data location and the name.
var kept = struct {
	sync.Mutex
	rows map[string]map[string]Row
}{rows: map[string]map[string]Row{}}

type rowsOf layout.Layout

func (l rowsOf) Row(name string) (Row, error) {
	kept.Lock()
	defer kept.Unlock()
	r, ok := kept.rows[l.Data][name]
	if !ok {
		return r, ErrNotInstalled
	}
	return r, nil
}

func (l rowsOf) Write(name string, from int64, rec *Record) error {
	kept.Lock()
	defer kept.Unlock()
	r := kept.rows[l.Data][name]
	if r.Revision != from {
		return ErrChanged
	}
	if rec == nil {
		delete(kept.rows[l.Data], name)
		return nil
	}
	l.put(name, Row{Record: *rec, Revision: from + 1})
	return nil
}

func (l rowsOf) put(name string, r Row) {
	if kept.rows[l.Data] == nil {
		kept.rows[l.Data] = map[string]Row{}
	}
	kept.rows[l.Data][name] = r
}

// change writes the row of the extension name as fn makes it.
func change(lay layout.Layout, name string, fn func(*Row)) {
	kept.Lock()
	defer kept.Unlock()
	r := kept.rows[lay.Data][name]
	r.Revision++
	fn(&r)
	rowsOf(lay).put(name, r)
}

func save(lay layout.Layout, name string, rec Record) error {
	change(lay, name, func(r *Row) { r.Record = rec })
	return nil
}

func saves(lay layout.Layout, name string) func(Record) error {
	return func(r Record) error { return save(lay, name, r) }
}

func version(lay layout.Layout, name string) string {
	r, _ := rowsOf(lay).Row(name)
	return r.Version
}

func open(lay layout.Layout, h manifest.Host, name string) (*Installed, error) {
	r, err := rowsOf(lay).Row(name)
	if err != nil {
		return nil, err
	}
	return Look(lay, h, name, r), nil
}

func list(lay layout.Layout, h manifest.Host) []*Installed {
	kept.Lock()
	names := slices.Sorted(maps.Keys(kept.rows[lay.Data]))
	kept.Unlock()
	var out []*Installed
	for _, n := range names {
		x, _ := open(lay, h, n)
		out = append(out, x)
	}
	return out
}
