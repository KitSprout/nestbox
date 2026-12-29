package extensions

import (
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
)

// What a worker read may be old by the time its answer goes out: a tick taken away, the
// extension removed, or an update that began meanwhile refuse the run all the same.
func TestARunReadBeforeAChangeIsRefusedAfterIt(t *testing.T) {
	x := func(a extension.Allowed) *extension.Installed {
		return &extension.Installed{Name: "notes", Manifest: &manifest.Manifest{Commands: []manifest.Command{{Name: "add", Kind: manifest.Action}}},
			Record: extension.Record{Allowed: map[string]extension.Allowed{"add": a}}}
	}
	args, web := extension.RunArgs{Extension: "notes", Command: "add"}, extension.RunCaller{Session: true, Tool: true, Folder: "web"}
	for name, c := range map[string]struct {
		now  []*extension.Installed
		o    ordered
		code string
	}{
		"nothing changed":           {[]*extension.Installed{x(extension.Allowed{All: true})}, ordered{there: true}, ""},
		"the tick is gone":          {[]*extension.Installed{x(extension.Allowed{Folders: []string{"docs"}})}, ordered{there: true}, api.CodeNotAllowed},
		"the extension is gone":     {nil, ordered{there: true}, api.CodeNotFound},
		"it was gone when read":     {[]*extension.Installed{x(extension.Allowed{All: true})}, ordered{}, api.CodeNotFound},
		"refused when it was asked": {[]*extension.Installed{x(extension.Allowed{All: true})}, ordered{there: true, refused: &api.Error{Code: "x"}}, "x"},
	} {
		r := &runs{book: &book{list: c.now}}
		code := ""
		if e := r.verdict(args, web, c.o); e != nil {
			code = e.Code
		}
		if code != c.code {
			t.Errorf("%s: %q", name, code)
		}
	}
}
