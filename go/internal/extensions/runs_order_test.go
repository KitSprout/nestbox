package extensions

import (
	"testing"
	"time"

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
		now      []*extension.Installed
		changing bool // since the request came
		known    bool // since before it
		o        ordered
		code     string
	}{
		"nothing changed":           {[]*extension.Installed{x(extension.Allowed{All: true})}, false, false, ordered{there: true}, ""},
		"the tick is gone":          {[]*extension.Installed{x(extension.Allowed{Folders: []string{"docs"}})}, false, false, ordered{there: true}, api.CodeNotAllowed},
		"the extension is gone":     {nil, false, false, ordered{there: true}, api.CodeNotFound},
		"an update began":           {[]*extension.Installed{x(extension.Allowed{All: true})}, true, false, ordered{there: true}, extension.CodeChanging},
		"files were being moved":    {[]*extension.Installed{x(extension.Allowed{All: true})}, false, false, ordered{there: true, moving: true}, extension.CodeChanging},
		"an earlier one cut off":    {[]*extension.Installed{x(extension.Allowed{All: true})}, false, true, ordered{there: true}, ""},
		"it was gone when read":     {[]*extension.Installed{x(extension.Allowed{All: true})}, false, false, ordered{}, api.CodeNotFound},
		"refused when it was asked": {[]*extension.Installed{x(extension.Allowed{All: true})}, false, false, ordered{there: true, refused: &api.Error{Code: "x"}}, "x"},
	} {
		r := &runs{book: &book{list: c.now}, services: &services{changing: map[string]time.Time{}}}
		var soon time.Time
		if c.known {
			soon = time.Unix(1, 0)
			r.services.changing["notes"] = soon
		}
		if c.changing {
			r.services.changing["notes"] = time.Unix(2, 0)
		}
		code := ""
		if e := r.verdict(args, web, c.o, soon); e != nil {
			code = e.Code
		}
		if code != c.code {
			t.Errorf("%s: %q", name, code)
		}
	}
}
