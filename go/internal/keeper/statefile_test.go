package keeper

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/switchlog"
)

// olderState is a state file of the first form, with everything that is taken
// over from it and the trials that are not.
const olderState = `{
  "schema": 1,
  "desired": {"specs": [{"folder": "web", "exe": "/bin/sh", "args": ["-c", "exit 0"], "cwd": "/", "env": null, "tty": false,
    "restart": {"delays": ["0s"], "stable_after": "10m0s"}, "stop_grace": "30s", "start_delay": "0s", "spec_id": "x"}],
    "disabled": ["api"], "holds": [{"folder": "docs", "module": "online", "reason": "r"}]},
  "services": {},
  "pending_records": [{"at": "2027-03-02T14:00:00Z", "kind": "service_exited", "detail": "web exit 1"}],
  "warden_versions": {"known_good": {"exe": "/x/nestbox", "version": "0.4.1", "keeper": "0.4.1"}, "bad": ["0.3.9"]},
  "keeper_trial": {"exe": "/x", "version": "0.4.2", "from": "0.4.1", "start": "2027-03-02T14:00:00Z", "attempts": 1}
}
`

// The file names each service by its kind and name, so that a folder and an
// extension of one name stay two, and one of a kind this version does not know
// comes back as it was.
func TestTheStateFileNamesServicesByKindAndName(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "keeper.json")
	spec := func(svc ipc.Service) ipc.LaunchSpec {
		sp := shSpec("", "x")
		sp.Service = svc
		return sp.WithID()
	}
	notes, sameName, run := ipc.Extension("notes"), ipc.Folder("notes"), ipc.Service{Kind: "run", Name: "7"}
	st := statefile.State{Schema: statefile.Schema, Services: map[ipc.Service]statefile.ProcRef{notes: {PID: 3}, sameName: {PID: 2}, run: {PID: 4}}, Desired: statefile.Desired{
		Specs: []ipc.LaunchSpec{spec(ipc.Folder("entry")), spec(sameName), spec(notes), spec(run)}, Disabled: []ipc.Service{sameName},
		Holds: []ipc.Hold{{Service: notes, Module: "m", Reason: "r"}}}}
	if err := statefile.Save(path, st); err != nil {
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
				t.Errorf("the file names a service by one text: %v", m)
			}
			out = append(out, m["kind"].(string)+"/"+m["name"].(string))
		}
		return out
	}
	for _, x := range []struct{ got, want []string }{
		{names(f.Desired.Specs), []string{"entry/entry", "folder/notes", "extension/notes", "run/7"}},
		{names(f.Desired.Disabled), []string{"folder/notes"}}, {names(f.Desired.Holds), []string{"extension/notes"}},
		{names(f.Services), []string{"extension/notes", "run/7", "folder/notes"}},
	} {
		if !slices.Equal(x.got, x.want) {
			t.Errorf("the file names %q, want %q", x.got, x.want)
		}
	}
	got, err := statefile.Load(path)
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
	specs, err := statefile.ReadSpecs(l)
	if err != nil || len(specs) != 1 || specs[0].Name != "web" {
		t.Fatalf("the specs read: %+v, %v", specs, err)
	}
	k, _ := quietKeeper(l)
	k.open(nil)
	if st := readState(t, l); len(st.Desired.Specs) != 1 || len(st.PendingRecords) != 1 || st.WardenVersions != nil || st.KeeperTrial != nil {
		t.Errorf("taken over: %+v", st)
	}
	k.applyDesired(statefile.Desired{})
	if st, err := statefile.Read(l); err != nil || len(st.Desired.Specs) != 0 {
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
			writeState(t, l, statefile.State{Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec(own, "x")}}})
		}
		st, err := statefile.Read(l)
		if err != nil || len(st.Desired.Specs) != 1 || st.Desired.Specs[0].Name != tc.want {
			t.Errorf("%s: read %+v, %v; want that of %s", name, st.Desired.Specs, err, tc.want)
		}
	}
}

// The state that 0.4.1 itself left comes over whole, each service as the entry's
// or a folder's; a keeper that ends between taking it over and its warden's
// start takes the same over again, and one that starts later keeps its own.
func TestTheStateOfARealOlderKeeperIsTakenOver(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "app", "testdata", "releases", "0.4.1", "data", "run", "keeper-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var left struct {
		Desired struct {
			Specs    []map[string]any
			Disabled []string
		}
		Services map[string]statefile.ProcRef
	}
	if err := json.Unmarshal(b, &left); err != nil || len(left.Desired.Specs) == 0 || len(left.Services) == 0 {
		t.Fatalf("the file of 0.4.1: %v, %+v", err, left)
	}
	l := newLayout(t)
	if err := putFile(l.KeeperState(), string(b)); err != nil {
		t.Fatal(err)
	}
	handed := aSwitch(func(j *switchlog.Journal) { handedOver(j); j.From, j.To = "0.4.1", harnessVersion })
	for _, try := range []string{"at first", "after a crash"} {
		k, _ := quietKeeper(l)
		got, err := k.openState(handed)
		if err != nil || len(got.Desired.Specs) != len(left.Desired.Specs) || len(got.Services) != len(left.Services) {
			t.Fatalf("%s: %+v, %v", try, got, err)
		}
		for i, sp := range got.Desired.Specs {
			was := left.Desired.Specs[i]
			short := was["folder"].(string)
			if sp.Service != ipc.Folder(short) || sp.SpecID != was["spec_id"] || sp.Cwd != was["cwd"] || len(sp.Env) != len(was["env"].([]any)) {
				t.Errorf("%s: the spec of %s is %+v", try, short, sp)
			}
		}
		for short, r := range left.Services {
			if now := got.Services[ipc.Folder(short)]; !reflect.DeepEqual(now, r) {
				t.Errorf("%s: the process of %s is %+v, was %+v", try, short, now, r)
			}
		}
		if !slices.Equal(got.Desired.Disabled, []ipc.Service{ipc.Folder(left.Desired.Disabled[0])}) || got.Warden == nil || got.WardenVersions != nil {
			t.Errorf("%s: %+v, the warden %+v, the versions %+v", try, got.Desired.Disabled, got.Warden, got.WardenVersions)
		}
		if own, err := statefile.Load(l.KeeperFile()); err != nil || !reflect.DeepEqual(statefile.ToFile(own), statefile.ToFile(got)) {
			t.Errorf("%s: its own file holds %+v, %v", try, own, err)
		}
	}
	if err := statefile.Save(l.KeeperFile(), statefile.State{Desired: statefile.Desired{Disabled: []ipc.Service{ipc.Extension("notes")}}}); err != nil {
		t.Fatal(err)
	}
	k, _ := quietKeeper(l)
	handed.Stage = switchlog.StageStart
	if got, err := k.openState(handed); err != nil || !slices.Equal(got.Desired.Disabled, []ipc.Service{ipc.Extension("notes")}) {
		t.Errorf("once it was taken over: %+v, %v", got.Desired, err)
	}
	if now, _ := os.ReadFile(l.KeeperState()); string(now) != string(b) {
		t.Error("the file of 0.4.1 was changed")
	}
}

// What a keeper before this one noted says so when a warden gets it: its count of
// restarts is not this keeper's.
//
//gate:slow runs a real warden as a process
func TestTheRecordsOfAnEarlierKeeperSaySo(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	web := ipc.Folder("web")
	st := statefile.Empty()
	st.PendingRecords = []ipc.Record{{At: time.Date(2027, 3, 2, 14, 0, 0, 0, time.UTC), Kind: ipc.RecordServiceExited, Service: &web,
		Detail: "web exit 1", Proc: &ipc.ServiceProc{Service: web, State: ipc.StateExited, Restarts: 5}}}
	writeState(t, l, st)
	h := startHarness(t, l)
	h.hello()
	if m := h.waitMsg(ipc.TypePendingRecords); len(m.Records) != 1 || !m.Records[0].Earlier || m.Records[0].Proc.Restarts != 5 {
		t.Fatalf("records %+v", m.Records)
	}
}
