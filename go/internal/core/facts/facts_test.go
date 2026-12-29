package facts

import (
	"encoding/json"
	"testing"
	"time"

	"nestbox/internal/ipc"
)

func TestWhatIsOfNoKnownAccountIsNeverAnothers(t *testing.T) {
	t.Parallel()
	web := ipc.Folder("web")
	for _, c := range []struct {
		what, inUse, of string
		want            bool
	}{
		{"no account known", "", "org1", true},
		{"nothing known", "", "", true},
		{"of no known account", "org1", "", true},
		{"the same", "org1", "org1", true},
		{"another", "org1", "org2", false},
	} {
		f := NewTable()
		if c.inUse != "" {
			f.Apply(SetAccount(c.inUse))
		}
		f.Apply(SetStartedUnder(web, c.of))
		if got := f.OfAccountInUse(c.of); got != c.want {
			t.Errorf("%s: of the account in use %v", c.what, got)
		}
		if got := f.OtherAccount(web); got == c.want {
			t.Errorf("%s: a service under another account %v", c.what, got)
		}
	}
}

// The keeper's report is read anew each time, and by the next warden: one start is
// one run in whatever zone it is written.
func TestOneStartIsOneRunInEveryForm(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 123456789, time.UTC)
	p := ipc.ServiceProc{PID: 7, Start: at}
	b, err := json.Marshal(at.In(time.FixedZone("", 8*3600)))
	if err != nil {
		t.Fatal(err)
	}
	var read time.Time
	if err := json.Unmarshal(b, &read); err != nil {
		t.Fatal(err)
	}
	if q := (ipc.ServiceProc{PID: 7, Start: read}); RunOf(p) != RunOf(q) || RunOf(p) == (Run{}) {
		t.Errorf("%+v and %+v", RunOf(p), RunOf(q))
	}
	if q := (ipc.ServiceProc{PID: 7, Start: at, Run: "boot-b:100"}); RunOf(q).Name != q.Run || RunOf(p) == RunOf(q) {
		t.Errorf("%+v", RunOf(q))
	}
	if RunOf(ipc.ServiceProc{Start: at}) != (Run{}) {
		t.Error("a state without a process names a run")
	}
}

func TestASessionInTheBackgroundIsNoneOfItsFoldersService(t *testing.T) {
	f := NewTable()
	f.Apply(SetSession("a", &Session{ID: "a", Folder: "web"}))
	f.Apply(SetSession("b", &Session{ID: "b", Folder: "web", Background: true}))
	if got := f.ServiceSessions("web"); len(got) != 1 || got[0] != "a" || len(f.Sessions("web")) != 2 {
		t.Errorf("of the service %v, in all %v", got, f.Sessions("web"))
	}
}
