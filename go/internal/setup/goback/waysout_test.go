package goback

import "testing"

func TestTheWaysOutOfADatabaseOfALaterVersionAreNamed(t *testing.T) {
	t.Parallel()
	const (
		brings = "Run 'nestbox install --version 0.6.0' to bring the version that wrote it"
		back   = "; 'nestbox install --version 0.5.0' after that goes back to this one, with the data as it was saved before the update"
		moves  = ". Or move /data/nestbox.db away: nestbox then goes on with its newest copy of the database that it can read, or with an empty one."
	)
	for _, c := range []struct {
		n    Newer
		want string
	}{
		{Newer{By: "0.6.0", Database: "/data/nestbox.db", Kept: true}, brings + back + moves},
		{Newer{By: "0.6.0", Database: "/data/nestbox.db"}, brings + moves},
		{Newer{By: "0.6.0", Kept: true}, brings + back + "."},
		{Newer{By: "0.6.0", Running: "0.5.0-dev", Kept: true}, brings + "."},
		{Newer{By: "0.6.0-dev", Database: "/data/nestbox.db", Kept: true}, "Install a newer nestbox" + moves},
		{Newer{By: "0.6.0", Database: "/data/nestbox.db", Kept: true, Platform: true}, "Update the app to nestbox 0.6.0, which wrote it, or later" + moves},
		{Newer{Platform: true}, "Update the app to a newer nestbox."},
	} {
		if c.n.Running == "" {
			c.n.Running = "0.5.0"
		}
		if got := c.n.WaysOut(); got != c.want {
			t.Errorf("%+v:\n%s\nwant\n%s", c.n, got, c.want)
		}
	}
}
