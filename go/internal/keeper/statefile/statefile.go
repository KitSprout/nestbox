// Package statefile is the keeper's state and the files that hold it:
// run/keeper.json, and run/keeper-state.json of the versions before it, which is
// only read. The keeper writes it; a command reads it that has to do without the
// keeper or the warden.
package statefile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
)

// firstWithFile is the first version that writes run/keeper.json; those
// before it write run/keeper-state.json.
const firstWithFile = "0.5.0"

// WroteOlder says whether version keeps its keeper's state in the file of
// the first form.
func WroteOlder(version string) bool {
	return releases.ValidVersion(version) && releases.Compare(version, firstWithFile) < 0
}

// fileState is the state as the file holds it, each service by its kind and
// name.
type (
	fileState struct {
		Schema         int          `json:"schema"`
		Desired        Desired      `json:"desired"`
		Warden         *ProcRef     `json:"warden,omitempty"`
		Services       []fileProc   `json:"services"`
		Processes      []Process    `json:"processes"` // for other versions; its form stays as it is
		PendingRecords []ipc.Record `json:"pending_records,omitempty"`
	}
	fileProc struct {
		ipc.Service
		ProcRef
	}
)

// fields are the names of fileState's fields.
var fields = func() (out []string) {
	t := reflect.TypeFor[fileState]()
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		out = append(out, name)
	}
	return out
}()

// SortedServices are the keys of m in the order the file has them.
func SortedServices[V any](m map[ipc.Service]V) []ipc.Service {
	return slices.SortedFunc(maps.Keys(m), ipc.CompareServices)
}

func ToFile(st State) fileState {
	// An empty list is written as one, not as null.
	d := Desired{Specs: append([]ipc.LaunchSpec{}, st.Desired.Specs...), Disabled: append([]ipc.Service{}, st.Desired.Disabled...),
		Holds: append([]ipc.Hold{}, st.Desired.Holds...)}
	f := fileState{Schema: Schema, Desired: d, Warden: st.Warden, PendingRecords: st.PendingRecords,
		Services: []fileProc{}, Processes: processesOf(st)}
	for _, svc := range SortedServices(st.Services) {
		f.Services = append(f.Services, fileProc{svc, st.Services[svc]})
	}
	return f
}

func (f fileState) state() State {
	st := State{Schema: f.Schema, Desired: f.Desired, Warden: f.Warden, Services: map[ipc.Service]ProcRef{}, PendingRecords: f.PendingRecords}
	for _, p := range f.Services {
		st.Services[p.Service] = p.ProcRef
	}
	return st
}

// OlderFile is a state file of the first form, whose services are the entry
// and the folders, each by its short name. What it says of trials is not read:
// a version that writes run/keeper.json takes no trial over from one that does
// not.
type OlderFile struct {
	Schema  int `json:"schema"`
	Desired struct {
		Specs []struct {
			Folder string `json:"folder"`
			ipc.LaunchSpec
		} `json:"specs"`
		Disabled []string `json:"disabled"`
		Holds    []struct {
			Folder string `json:"folder"`
			ipc.Hold
		} `json:"holds"`
	} `json:"desired"`
	Warden         *ProcRef           `json:"warden"`
	Services       map[string]ProcRef `json:"services"`
	PendingRecords []ipc.Record       `json:"pending_records"`
}

func (o OlderFile) state() State {
	st := State{Schema: o.Schema, Warden: o.Warden, Services: map[ipc.Service]ProcRef{}, PendingRecords: o.PendingRecords}
	for _, sp := range o.Desired.Specs {
		sp.Service = ipc.Folder(sp.Folder)
		st.Desired.Specs = append(st.Desired.Specs, sp.LaunchSpec)
	}
	for _, short := range o.Desired.Disabled {
		st.Desired.Disabled = append(st.Desired.Disabled, ipc.Folder(short))
	}
	for _, h := range o.Desired.Holds {
		h.Service = ipc.Folder(h.Folder)
		st.Desired.Holds = append(st.Desired.Holds, h.Hold)
	}
	for short, r := range o.Services {
		st.Services[ipc.Folder(short)] = r
	}
	return st
}

// Load reads the state file; a missing file is an empty state, an
// unreadable one an error (the caller starts empty and logs it).
func Load(path string) (State, error) {
	var f fileState
	if ok, err := readJSON(path, &f); err != nil || !ok {
		return Empty(), err
	}
	st := f.state()
	var all map[string]json.RawMessage
	if _, err := readJSON(path, &all); err != nil {
		return Empty(), err
	}
	for name := range all {
		if !slices.ContainsFunc(fields, func(f string) bool { return strings.EqualFold(f, name) }) { // as they are read
			if st.unknown == nil {
				st.unknown = map[string]json.RawMessage{}
			}
			st.unknown[name] = all[name]
		}
	}
	return st, nil
}

// LoadOlder reads a state file of the first form; ok is false when there is
// none.
func LoadOlder(path string) (st State, ok bool, err error) {
	var o OlderFile
	if ok, err = readJSON(path, &o); err != nil || !ok {
		return Empty(), ok, err
	}
	return o.state(), true, nil
}

func readJSON(path string, into any) (ok bool, err error) {
	b, ok, err := fsx.ReadIfExists(path)
	if err != nil || !ok {
		return false, err
	}
	if err := json.Unmarshal(b, into); err != nil {
		return true, fmt.Errorf("state file %s: %w", path, err)
	}
	return true, nil
}

// Save writes the state, and after it the fields of the file that this version does
// not know, as they were.
func Save(path string, st State) error {
	b, err := json.MarshalIndent(ToFile(st), "", "  ")
	if err == nil && len(st.unknown) > 0 {
		var rest []byte
		rest, err = json.MarshalIndent(st.unknown, "", "  ")
		b = append(append(bytes.TrimSuffix(b, []byte("\n}")), ','), rest[1:]...)
	}
	if err != nil {
		return err
	}
	return fsx.WriteFile(path, append(b, '\n'), layout.FileMode)
}

// Read is the keeper's state as its files hold it, for whoever has to do
// without the keeper or the warden: that of the version bin/nestbox names, in
// whose place the other counts only when it is missing.
func Read(lay layout.Layout) (State, error) {
	older := WroteOlder(linkedVersion(lay))
	if _, err := os.Lstat(lay.KeeperFile()); !older && !errors.Is(err, fs.ErrNotExist) {
		return Load(lay.KeeperFile())
	}
	if st, ok, err := LoadOlder(lay.KeeperState()); ok || err != nil {
		return st, err
	}
	return Load(lay.KeeperFile())
}

// linkedVersion is the version whose executable bin/nestbox names, "" when it
// names none.
func linkedVersion(lay layout.Layout) string {
	exe, err := os.Readlink(lay.Bin())
	v := filepath.Base(filepath.Dir(exe))
	if err != nil || exe != lay.NestboxExe(v) {
		return ""
	}
	return v
}

// ReadOf is the state as the keeper of version left it, for one that is to
// end: a version that writes the file of the first form is known by that file,
// also where a later version left one of its own beside it.
func ReadOf(lay layout.Layout, version string) (State, error) {
	if WroteOlder(version) {
		if st, ok, err := LoadOlder(lay.KeeperState()); ok || err != nil {
			return st, err
		}
	}
	return Read(lay)
}

// ReadSpecs reads the launch specs the keeper holds, for a command that has to
// do without the warden.
func ReadSpecs(lay layout.Layout) ([]ipc.LaunchSpec, error) {
	st, err := Read(lay)
	return st.Desired.Specs, err
}

// Process is one that a keeper runs, as other versions read it.
type Process struct {
	PID  int    `json:"pid"`
	Run  string `json:"run"`
	PGID int    `json:"pgid"`
}

// ReadProcesses is the list in the state file at path, whatever else its form
// is; empty without the file or the list.
func ReadProcesses(path string) []Process {
	var f struct {
		Processes []Process `json:"processes"`
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &f) != nil {
		return nil
	}
	return f.Processes
}

// processesOf lists the warden and the services of st.
func processesOf(st State) []Process {
	out := []Process{}
	add := func(r ProcRef) { out = append(out, Process{PID: r.PID, Run: r.Run, PGID: r.PGID}) }
	if st.Warden != nil {
		add(*st.Warden)
	}
	for _, svc := range SortedServices(st.Services) {
		add(st.Services[svc])
	}
	return out
}
