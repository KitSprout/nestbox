package facts

import (
	"testing"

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
