package keeper

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// firstWithFile is the first version that writes run/keeper.json; those
// before it write run/keeper-state.json.
const firstWithFile = "0.5.0"

// wroteOlderFile says whether version keeps its keeper's state in the file of
// the first form.
func wroteOlderFile(version string) bool {
	return releases.ValidVersion(version) && releases.Compare(version, firstWithFile) < 0
}

// The kinds of service as the file names them.
const (
	kindEntry     = "entry"
	kindFolder    = "folder"
	kindExtension = "extension"
)

// service names a service by its kind and name.
type service struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// serviceOf is the service that key names: a folder's short name, "entry", or
// a name after its kind and a colon.
func serviceOf(key string) service {
	if name, ok := ipc.ExtensionOf(key); ok {
		return service{kindExtension, name}
	}
	if kind, name, ok := strings.Cut(key, ":"); ok {
		return service{kind, name}
	}
	if key == kindEntry {
		return service{kindEntry, key}
	}
	return service{kindFolder, key}
}

// key is the service's key in memory and in the messages. One of a kind this
// keeper does not know keeps its kind, so it comes back out as it was.
func (s service) key() string {
	switch s.Kind {
	case kindEntry, kindFolder:
		return s.Name
	case kindExtension:
		return ipc.ExtensionKey(s.Name)
	}
	return s.Kind + ":" + s.Name
}

// The state as the file holds it.
type (
	fileState struct {
		Schema         int             `json:"schema"`
		Desired        fileDesired     `json:"desired"`
		Warden         *ProcRef        `json:"warden,omitempty"`
		Services       []fileProc      `json:"services"`
		Processes      []process       `json:"processes"` // for other versions; its form stays as it is
		PendingRecords []ipc.Record    `json:"pending_records,omitempty"`
		WardenVersions *WardenVersions `json:"warden_versions,omitempty"`
		KeeperTrial    *KeeperTrial    `json:"keeper_trial,omitempty"`
	}
	fileDesired struct {
		Specs    []fileSpec `json:"specs"`
		Disabled []service  `json:"disabled"`
		Holds    []fileHold `json:"holds"`
	}
	fileSpec struct {
		service
		ipc.LaunchSpec
		Folder *string `json:"folder,omitempty"` // takes the place of the spec's own key; never set
	}
	fileHold struct {
		service
		Module string `json:"module"`
		Reason string `json:"reason"`
	}
	fileProc struct {
		service
		ProcRef
	}
)

func toFile(st State) fileState {
	f := fileState{Schema: StateSchema, Warden: st.Warden, PendingRecords: st.PendingRecords, WardenVersions: st.WardenVersions,
		KeeperTrial: st.KeeperTrial, Services: []fileProc{}, Processes: processesOf(st),
		Desired: fileDesired{Specs: []fileSpec{}, Disabled: []service{}, Holds: []fileHold{}}}
	for _, sp := range st.Desired.Specs {
		f.Desired.Specs = append(f.Desired.Specs, fileSpec{service: serviceOf(sp.Folder), LaunchSpec: sp})
	}
	for _, key := range st.Desired.Disabled {
		f.Desired.Disabled = append(f.Desired.Disabled, serviceOf(key))
	}
	for _, h := range st.Desired.Holds {
		f.Desired.Holds = append(f.Desired.Holds, fileHold{service: serviceOf(h.Folder), Module: h.Module, Reason: h.Reason})
	}
	for _, key := range slices.Sorted(maps.Keys(st.Services)) {
		f.Services = append(f.Services, fileProc{serviceOf(key), st.Services[key]})
	}
	return f
}

func (f fileState) state() State {
	st := State{Schema: f.Schema, Warden: f.Warden, Services: map[string]ProcRef{}, PendingRecords: f.PendingRecords,
		WardenVersions: f.WardenVersions, KeeperTrial: f.KeeperTrial}
	for _, sp := range f.Desired.Specs {
		sp.LaunchSpec.Folder = sp.key()
		st.Desired.Specs = append(st.Desired.Specs, sp.LaunchSpec)
	}
	for _, s := range f.Desired.Disabled {
		st.Desired.Disabled = append(st.Desired.Disabled, s.key())
	}
	for _, h := range f.Desired.Holds {
		st.Desired.Holds = append(st.Desired.Holds, ipc.Hold{Folder: h.key(), Module: h.Module, Reason: h.Reason})
	}
	for _, p := range f.Services {
		st.Services[p.key()] = p.ProcRef
	}
	return st
}

// loadState reads the state file; a missing file is an empty state, an
// unreadable one an error (the caller starts empty and logs it).
func loadState(path string) (State, error) {
	var f fileState
	if ok, err := readJSON(path, &f); err != nil || !ok {
		return emptyState(), err
	}
	return f.state(), nil
}

// loadOlder reads a state file of the first form, without what it says of
// trials: a version that writes run/keeper.json takes no trial over from one
// that does not. ok is false when there is none.
func loadOlder(path string) (st State, ok bool, err error) {
	st = emptyState()
	if ok, err = readJSON(path, &st); err != nil || !ok {
		return emptyState(), ok, err
	}
	st.WardenVersions, st.KeeperTrial = nil, nil
	if st.Services == nil {
		st.Services = map[string]ProcRef{}
	}
	return st, true, nil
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

func saveState(path string, st State) error {
	b, err := json.MarshalIndent(toFile(st), "", "  ")
	if err != nil {
		return err
	}
	return fsx.WriteFile(path, append(b, '\n'), layout.FileMode)
}

// ReadState is the keeper's state as its files hold it, for whoever has to do
// without the keeper or the warden: that of the version bin/nestbox names, in
// whose place the other counts only when it is missing.
func ReadState(lay layout.Layout) (State, error) {
	older := wroteOlderFile(linkedVersion(lay))
	if _, err := os.Lstat(lay.KeeperFile()); !older && !errors.Is(err, fs.ErrNotExist) {
		return loadState(lay.KeeperFile())
	}
	if st, ok, err := loadOlder(lay.KeeperState()); ok || err != nil {
		return st, err
	}
	return loadState(lay.KeeperFile())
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

// ReadStateOf is the state as the keeper of version left it, for one that is to
// end: a version that writes the file of the first form is known by that file,
// also where a later version left one of its own beside it.
func ReadStateOf(lay layout.Layout, version string) (State, error) {
	if wroteOlderFile(version) {
		if st, ok, err := loadOlder(lay.KeeperState()); ok || err != nil {
			return st, err
		}
	}
	return ReadState(lay)
}

// ReadSpecs reads the launch specs the keeper holds, for a command that has to
// do without the warden.
func ReadSpecs(lay layout.Layout) ([]ipc.LaunchSpec, error) {
	st, err := ReadState(lay)
	return st.Desired.Specs, err
}

// takesOlder says whether the keeper of version, which finds j at its start,
// takes the state over from the file of the first form although it has one of
// its own: the version it takes over from wrote that one last, and its own is
// from an earlier time.
func takesOlder(j *switchlog.Journal, version string) bool {
	return j.UnderWay() && j.Stage == switchlog.StageKeeper && j.To == version && wroteOlderFile(j.From)
}

// openState is the state a keeper starts from. Where it comes from the file of
// the first form, it is written into the keeper's own before anything else is
// done; that file stays as it is, for the version that wrote it.
func (k *keeper) openState(j *switchlog.Journal) (State, error) {
	own, older := k.cfg.Layout.KeeperFile(), k.cfg.Layout.KeeperState()
	if _, err := os.Lstat(own); err == nil && !takesOlder(j, k.cfg.Version) {
		return loadState(own)
	}
	st, ok, err := loadOlder(older)
	if err == nil && !ok {
		return loadState(own)
	}
	if err != nil {
		return st, err
	}
	if err := saveState(own, st); err != nil {
		k.log.WarnErr("keeper.state", logx.Code(err, "state_write_failed"), "The state taken over from an earlier version could not be written yet.")
		return st, nil
	}
	k.log.Info("keeper.state", "The state was taken over from the file of an earlier version.", "specs", len(st.Desired.Specs),
		"disabled", len(st.Desired.Disabled), "holds", len(st.Desired.Holds), "records", len(st.PendingRecords))
	return st, nil
}

// process is one that a keeper runs, as other versions read it.
type process struct {
	PID  int    `json:"pid"`
	Run  string `json:"run"`
	PGID int    `json:"pgid"`
}

// readProcesses is the list in the state file at path, whatever else its form
// is; empty without the file or the list.
func readProcesses(path string) []process {
	var f struct {
		Processes []process `json:"processes"`
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &f) != nil {
		return nil
	}
	return f.Processes
}

// processesOf lists the warden and the services of st.
func processesOf(st State) []process {
	out := []process{}
	add := func(r ProcRef) { out = append(out, process{PID: r.PID, Run: r.Run, PGID: r.PGID}) }
	if st.Warden != nil {
		add(*st.Warden)
	}
	for _, key := range slices.Sorted(maps.Keys(st.Services)) {
		add(st.Services[key])
	}
	return out
}
