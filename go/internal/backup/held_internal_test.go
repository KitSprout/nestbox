package backup

import "testing"

func TestARefusalNamesTheHeldSessionsOfTheAccountInUseAndCountsTheOthers(t *testing.T) {
	rows := []sessionRow{{ID: "cse_a", LocalID: "a", Address: "box/web/1", Organization: "mine"},
		{ID: "cse_b", LocalID: "b", Address: "box/web/2", Organization: "theirs"}}
	shown := func(account string) bool { return account == "" || account == "mine" }
	for _, c := range []struct {
		held []string
		want string
	}{{nil, ", nor of any other session."}, {[]string{"a", "x"}, "; give one of: box/web/1, x."},
		{[]string{"a", "b"}, "; give one of: box/web/1; they hold 1 of another account than the one in use."},
		{[]string{"b"}, "; they hold 1 of another account than the one in use."}} {
		if got := heldText(c.held, rows, func(r sessionRow) string { return r.Address }, shown); got != c.want {
			t.Errorf("%v: %q, want %q", c.held, got, c.want)
		}
	}
}
