package extensions

import (
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/manifest"
)

// What a worker read may be old by the time its answer goes out: a tick taken away, the
// extension removed, or an update that began meanwhile refuse the run all the same.
func TestARunReadBeforeAChangeIsRefusedAfterIt(t *testing.T) {
	t.Parallel()
	x := func(a extform.Allowed) *extform.Installed {
		return &extform.Installed{Name: "notes", Manifest: &manifest.Manifest{Commands: []manifest.Command{{Name: "add", Kind: manifest.Action}}},
			Record: extform.Record{Allowed: map[string]extform.Allowed{"add": a}}}
	}
	args, web := extrun.RunArgs{Extension: "notes", Command: "add"}, programs.RunCaller{Session: true, Tool: true, Folder: "web"}
	for name, c := range map[string]struct {
		now  []*extform.Installed
		o    ordered
		code string
	}{
		"nothing changed":           {[]*extform.Installed{x(extform.Allowed{All: true})}, ordered{there: true}, ""},
		"the tick is gone":          {[]*extform.Installed{x(extform.Allowed{Folders: []string{"docs"}})}, ordered{there: true}, api.CodeNotAllowed},
		"the extension is gone":     {nil, ordered{there: true}, api.CodeNotFound},
		"it was gone when read":     {[]*extform.Installed{x(extform.Allowed{All: true})}, ordered{}, api.CodeNotFound},
		"refused when it was asked": {[]*extform.Installed{x(extform.Allowed{All: true})}, ordered{there: true, refused: &api.Error{Code: "x"}}, "x"},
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
