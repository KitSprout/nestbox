package kept_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/kept"
)

// holder is a module that keeps the core it was started with.
type holder struct{ c core.Core }

func (*holder) Name() string              { return "holder" }
func (*holder) Declare(*decl.Decl)        {}
func (h *holder) Start(c core.Core) error { h.c = c; return nil }

var all = []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0", "1.5.0", "1.6.0"}

// place is a warden and a shelf with the versions of all.
type place struct {
	*coretest.Harness
	c     core.Core
	shelf kept.Shelf
	g     kept.Grounds
	gone  []string
}

func newPlace(t *testing.T, kind decl.VersionKind, name string) *place {
	t.Helper()
	h := &holder{}
	p := &place{Harness: coretest.New(t, coretest.Options{Folders: []string{"a"}}, h), c: h.c}
	folder := filepath.Join(p.Layout.Data, "shelf")
	p.shelf = kept.Shelf{Kind: kind, Name: name, Folder: folder, IsVersion: func(v string) bool { return !strings.HasPrefix(v, ".") },
		Lock: func() (func(), error) {
			release, err := fsx.TryLock(filepath.Join(folder, ".lock"))
			if errors.Is(err, fsx.ErrLocked) {
				err = kept.ErrBusy
			}
			return release, err
		},
		Grounds: func() (kept.Grounds, error) { return p.g, nil },
		Gone:    func(v []string) { p.gone = append(p.gone, v...) }}
	p.fill()
	return p
}

func (p *place) fill() {
	p.T.Helper()
	for _, v := range append([]string{".before-1.0.0"}, all...) {
		if err := os.MkdirAll(filepath.Join(p.shelf.Folder, v, "bin"), 0o700); err != nil {
			p.T.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(p.shelf.Folder, "notes"), nil, 0o600); err != nil {
		p.T.Fatal(err)
	}
}

// left are the versions there after a sweep.
func (p *place) left() []string {
	p.T.Helper()
	kept.Sweep(p.c, p.shelf)
	p.Settle()
	entries, err := os.ReadDir(p.shelf.Folder)
	if err != nil {
		p.T.Fatal(err)
	}
	var out []string
	other := 0
	for _, e := range entries {
		if slices.Contains(all, e.Name()) {
			out = append(out, e.Name())
		} else {
			other++
		}
	}
	if other != 3 {
		p.T.Errorf("what is no version was deleted: %v", entries)
	}
	return out
}

// set writes a backup set that names versions; the function takes it away.
func set(t *testing.T, lay layout.Layout, v switchlog.Versions) func() {
	t.Helper()
	at := lay.BackupSet("set-20270302T141007Z-0.4.1")
	if err := os.MkdirAll(at, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := switchlog.WriteList(at, &switchlog.List{ID: filepath.Base(at), Versions: v}); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(at); err != nil {
			t.Fatal(err)
		}
	}
}

// Every ground keeps its version by itself, for every kind; and where several name one, the
// last of them that goes takes it along, not one before.
func TestEachGroundKeepsAVersionUntilTheLastIsGone(t *testing.T) {
	t.Parallel()
	const v = "1.3.0"
	for _, kind := range []struct {
		kind  decl.VersionKind
		name  string
		named switchlog.Versions
	}{
		{items.OfClaude, "", switchlog.Versions{ClaudeCode: v}},
		{items.OfNestbox, "", switchlog.Versions{Nestbox: v}},
		{items.OfExtension, "notes", switchlog.Versions{Extensions: map[string]string{"notes": v, "other": "1.4.0"}}},
	} {
		p := newPlace(t, kind.kind, kind.name)
		grounds := []func(*kept.Grounds){
			func(g *kept.Grounds) { g.InUse = v }, func(g *kept.Grounds) { g.Previous = v }, func(g *kept.Grounds) { g.Trial = []string{"0.1.0", v} },
			func(g *kept.Grounds) { g.Running = []string{"", v} }, func(g *kept.Grounds) { g.Placing = []string{v} },
		}
		for i, one := range grounds {
			p.fill()
			p.g = kept.Grounds{}
			if one(&p.g); !slices.Equal(p.left(), []string{v}) {
				t.Errorf("%s: ground %d alone: %v", kind.kind.Name, i, p.left())
			}
		}
		p.fill()
		unset := set(t, p.Layout, kind.named)
		for i := range grounds { // one after the other goes
			p.g = kept.Grounds{}
			for _, one := range grounds[i:] {
				one(&p.g)
			}
			if got := p.left(); !slices.Equal(got, []string{v}) {
				t.Errorf("%s: with the set and the grounds from %d on: %v", kind.kind.Name, i, got)
			}
		}
		p.g = kept.Grounds{}
		if got := p.left(); !slices.Equal(got, []string{v}) {
			t.Errorf("%s: with the set alone: %v", kind.kind.Name, got)
		}
		unset()
		if got := p.left(); len(got) != 0 || !slices.Contains(p.gone, v) {
			t.Errorf("%s: with nothing left: %v, told of %v", kind.kind.Name, got, p.gone)
		}
	}
}

func TestASwitchUnderWayKeepsWhatItNames(t *testing.T) {
	t.Parallel()
	p := newPlace(t, items.OfNestbox, "")
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.3.0", ByWay: []string{"1.2.0"}}
	j.Begin(switchlog.StageBackup, coretest.Start)
	coretest.PlantJournal(t, p.Layout, j)
	if got := p.left(); !slices.Equal(got, []string{"1.0.0", "1.2.0", "1.3.0"}) {
		t.Errorf("under way: %v", got)
	}
	j.End(switchlog.OutcomeDone, "", "", coretest.Start)
	coretest.PlantJournal(t, p.Layout, j)
	if got := p.left(); len(got) != 0 {
		t.Errorf("done: %v", got)
	}
}

// While anything that says what stays is not known, nothing is deleted, and the lock is let
// go; the next sweep deletes.
func TestNothingIsDeletedWhileItIsNotKnownWhatStays(t *testing.T) {
	t.Parallel()
	for name, prevent := range map[string]func(*place) (end func()){
		"a version that runs": func(p *place) func() { p.g.Unknown = "a"; return func() { p.g.Unknown = "" } },
		"the grounds": func(p *place) func() {
			was := p.shelf.Grounds
			p.shelf.Grounds = func() (kept.Grounds, error) { return p.g, errors.New("not read") }
			return func() { p.shelf.Grounds = was }
		},
		"a backup set": func(p *place) func() {
			end := set(p.T.(*testing.T), p.Layout, switchlog.Versions{})
			if err := os.WriteFile(filepath.Join(p.Layout.BackupSet("set-20270302T141007Z-0.4.1"), "manifest.json"), []byte("{"), 0o600); err != nil {
				p.T.Fatal(err)
			}
			return end
		},
		"the journal": func(p *place) func() {
			coretest.PlantUnreadableJournal(p.T.(*testing.T), p.Layout)
			return func() { _ = os.Remove(p.Layout.SwitchJournal()) }
		},
		"a version being placed": func(p *place) func() {
			release, err := p.shelf.Lock()
			if err != nil {
				p.T.Fatal(err)
			}
			return release
		},
		"a fetch that began since": func(p *place) func() {
			p.shelf.Busy = func() bool { return true }
			return func() { p.shelf.Busy = nil }
		},
	} {
		p := newPlace(t, items.OfClaude, "")
		p.g.InUse = "1.0.0"
		end := prevent(p)
		for range 2 {
			if got := p.left(); !slices.Equal(got, all) || len(p.gone) != 0 {
				t.Errorf("%s: %v, told of %v", name, got, p.gone)
			}
		}
		end()
		if got := p.left(); !slices.Equal(got, []string{"1.0.0"}) {
			t.Errorf("%s, known again: %v", name, got)
		}
	}
}

// A kind that only a test declares is swept by the same rule, folders that are only for
// reading too.
func TestAKindOnlyATestDeclaresIsSweptByTheSameRule(t *testing.T) {
	t.Parallel()
	p := newPlace(t, decl.VersionKind{Name: "tool", Program: "Tool", Doc: "Its versions.", Back: "the one before"}, "")
	p.g = kept.Grounds{InUse: "1.6.0", Previous: "1.5.0"}
	if err := os.Chmod(filepath.Join(p.shelf.Folder, "1.1.0"), 0o500); err != nil { // as a preparation can leave one
		t.Fatal(err)
	}
	if got := p.left(); !slices.Equal(got, []string{"1.5.0", "1.6.0"}) || !slices.Contains(p.gone, "1.1.0") {
		t.Errorf("%v, told of %v", got, p.gone)
	}
	// With nothing to delete nobody finds the lock taken.
	p.shelf.Lock = func() (func(), error) { t.Error("locked for nothing"); return func() {}, nil }
	if got := p.left(); !slices.Equal(got, []string{"1.5.0", "1.6.0"}) {
		t.Errorf("%v", got)
	}
}
