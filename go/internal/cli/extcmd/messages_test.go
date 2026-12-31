package extcmd

import (
	"testing"

	"nestbox/internal/extform"
)

// What is said once lists were changed tells what the host's is for, which no folder that the
// user ticked explains.
func TestWhatIsSaidOfTheHostsListTellsWhatItIsFor(t *testing.T) {
	l := lists{args: extform.DeliveryArgs{Extension: "desk"}}
	for _, c := range []struct {
		edits []extform.DeliveryEdit
		want  string
	}{
		{[]extform.DeliveryEdit{{Key: "folder.deliver", Folder: "web"}}, "The delivery list of web was changed."},
		{[]extform.DeliveryEdit{{Key: "defaults.deliver"}}, "The delivery list of the host was changed; messages of desk for no folder go by it."},
		{[]extform.DeliveryEdit{{Key: "defaults.deliver"}, {Key: "entry.deliver"}, {Key: "folder.deliver", Folder: "web"}},
			"The delivery lists of the host, the entry and web were changed; messages of desk for no folder go by the host's."},
	} {
		if got := l.changed(ofWhom(c.edits)); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}
