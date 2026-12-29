package switchlog

import "testing"

func TestTheWaysOutOfADatabaseOfALaterVersionAreNamed(t *testing.T) {
	t.Parallel()
	const (
		brings = "Run 'nestbox install --version 0.6.0' to bring the version that wrote it"
		back   = "; 'nestbox install --version 0.5.0' after that goes back to this one, with the data as it was saved before the update"
		moves  = ". Or move /data/nestbox.db away: nestbox then goes on with its newest copy of the database that it can read, or with an empty one."
	)
	for _, c := range []struct {
		by, database string
		kept         bool
		want         string
	}{
		{"0.6.0", "/data/nestbox.db", true, brings + back + moves},
		{"0.6.0", "/data/nestbox.db", false, brings + moves},
		{"0.6.0", "", true, brings + back + "."},
		{"", "/data/nestbox.db", true, "Install a newer nestbox" + moves},
	} {
		if got := WaysOut(c.by, "0.5.0", c.database, c.kept); got != c.want {
			t.Errorf("%+v:\n%s\nwant\n%s", c, got, c.want)
		}
	}
}
