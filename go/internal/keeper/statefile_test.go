package keeper

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"nestbox/internal/ipc"
)

// olderState is a state file of the first form, with everything that is taken
// over from it and the trials that are not.
const olderState = `{
  "schema": 1,
  "desired": {"specs": [{"folder": "web", "exe": "/bin/sh", "args": ["-c", "exit 0"], "cwd": "/", "env": null, "tty": false,
    "restart": {"delays": ["0s"], "stable_after": "10m0s"}, "stop_grace": "30s", "start_delay": "0s", "spec_id": "x"}],
    "disabled": ["api"], "holds": [{"folder": "ext:notes", "module": "extensions", "reason": "r"}]},
  "services": {},
  "pending_records": [{"at": "2027-03-02T14:00:00Z", "kind": "service_exited", "detail": "web exit 1"}],
  "warden_versions": {"known_good": {"exe": "/x/nestbox", "version": "0.4.1", "keeper": "0.4.1"}, "bad": ["0.3.9"]},
  "keeper_trial": {"exe": "/x", "version": "0.4.2", "from": "0.4.1", "start": "2027-03-02T14:00:00Z", "attempts": 1}
}
`

// The file names each service by its kind and name, whatever keys the messages
// use, and one of a kind this version does not know comes back as it was.
func TestTheStateFileNamesServicesByKindAndName(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "keeper.json")
	spec := func(key string) ipc.LaunchSpec { return shSpec(key, "x") }
	st := State{Schema: StateSchema, Services: map[string]ProcRef{"ext:notes": {PID: 3}, "web": {PID: 2}}, Desired: Desired{
		Specs: []ipc.LaunchSpec{spec("entry"), spec("web"), spec("ext:notes"), spec("run:7")}, Disabled: []string{"web"},
		Holds: []ipc.Hold{{Folder: "ext:notes", Module: "m", Reason: "r"}}}}
	if err := saveState(path, st); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	var f struct {
		Desired struct {
			Specs, Disabled, Holds []map[string]any
		}
		Services []map[string]any
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	names := func(ms []map[string]any) (out []string) {
		for _, m := range ms {
			if m["folder"] != nil {
				t.Errorf("a key of the messages is in the file: %v", m)
			}
			out = append(out, m["kind"].(string)+"/"+m["name"].(string))
		}
		return out
	}
	for _, x := range []struct{ got, want []string }{
		{names(f.Desired.Specs), []string{"entry/entry", "folder/web", "extension/notes", "run/7"}},
		{names(f.Desired.Disabled), []string{"folder/web"}}, {names(f.Desired.Holds), []string{"extension/notes"}},
		{names(f.Services), []string{"extension/notes", "folder/web"}},
	} {
		if !slices.Equal(x.got, x.want) {
			t.Errorf("the file names %q, want %q", x.got, x.want)
		}
	}
	got, err := loadState(path)
	if err != nil || !reflect.DeepEqual(got, st) {
		t.Errorf("read back as %+v, %v; want %+v", got, err, st)
	}
}

// Without a file of its own a keeper takes the older one over, once, and
// whoever reads the state without the keeper finds the same.
func TestTheOlderStateIsTakenOverOnce(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	if err := putFile(l.KeeperState(), olderState); err != nil {
		t.Fatal(err)
	}
	specs, err := ReadSpecs(l)
	if err != nil || len(specs) != 1 || specs[0].Folder != "web" {
		t.Fatalf("the specs read: %+v, %v", specs, err)
	}
	k, _ := quietKeeper(l)
	k.open(nil)
	if st := readState(t, l); len(st.Desired.Specs) != 1 || len(st.PendingRecords) != 1 || st.WardenVersions != nil || st.KeeperTrial != nil {
		t.Errorf("taken over: %+v", st)
	}
	k.applyDesired(Desired{})
	if st, err := ReadState(l); err != nil || len(st.Desired.Specs) != 0 {
		t.Errorf("the state read: %+v, %v", st.Desired, err)
	}
	k, _ = quietKeeper(l)
	k.open(nil)
	if len(k.st.Desired.Specs) != 0 {
		t.Errorf("the older file was read again: %+v", k.st.Desired)
	}
	if b, _ := os.ReadFile(l.KeeperState()); string(b) != olderState {
		t.Error("the older file was changed")
	}
}

// Who reads the state without the keeper takes the file of the version that
// bin/nestbox names: the other may be from before that version was gone back to.
func TestTheStateIsReadFromTheFileOfTheVersionInUse(t *testing.T) {
	t.Parallel()
	const older, own = "web", "docs"
	for name, tc := range map[string]struct {
		bin  string
		have []string
		want string
	}{
		"an older version":               {"0.4.1", []string{older, own}, older},
		"a version with this file":       {"0.5.0", []string{older, own}, own},
		"a version without a number":     {"dev", []string{older, own}, own},
		"no link":                        {"", []string{older, own}, own},
		"an older version, its file out": {"0.4.1", []string{own}, own},
		"a new version, its file out":    {"0.5.0", []string{older}, older},
	} {
		l := newLayout(t)
		if tc.bin != "" {
			repoint(t, l.Bin(), l.NestboxExe(tc.bin))
		}
		if slices.Contains(tc.have, older) {
			if err := putFile(l.KeeperState(), olderState); err != nil {
				t.Fatal(err)
			}
		}
		if slices.Contains(tc.have, own) {
			writeState(t, l, State{Desired: Desired{Specs: []ipc.LaunchSpec{shSpec(own, "x")}}})
		}
		st, err := ReadState(l)
		if err != nil || len(st.Desired.Specs) != 1 || st.Desired.Specs[0].Folder != tc.want {
			t.Errorf("%s: read %+v, %v; want that of %s", name, st.Desired.Specs, err, tc.want)
		}
	}
}
