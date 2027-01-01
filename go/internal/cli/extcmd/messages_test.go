package extcmd

import (
	"testing"

	"nestbox/internal/extform"
)

// What is said once lists were changed tells what the host's is for, which no folder that the
// user ticked explains.
func TestWhatIsSaidOfTheHostsListTellsWhatItIsFor(t *testing.T) {
	host, web := extform.DeliveryEdit{Key: "defaults.deliver"}, extform.DeliveryEdit{Key: "folder.deliver", Folder: "web"}
	for _, c := range []struct {
		edits           []extform.DeliveryEdit
		folders, follow []string
		want            string
	}{
		{[]extform.DeliveryEdit{web}, []string{"web"}, nil, "The delivery list of web was changed."},
		{[]extform.DeliveryEdit{host}, []string{"web"}, nil, "The delivery list of the host was changed; messages of desk for no folder go by it."},
		{[]extform.DeliveryEdit{host}, []string{"web", "entry"}, []string{"web", "entry"}, "The delivery list of the host was changed; messages of desk for web, the entry and no folder go by it."},
		{[]extform.DeliveryEdit{host, web}, []string{"web"}, nil, "The delivery lists of the host and web were changed; messages of desk for no folder go by the host's."},
		{[]extform.DeliveryEdit{host}, nil, nil, "The delivery list of the host was changed."}, // it sends nowhere any more
	} {
		l := lists{args: extform.DeliveryArgs{Extension: "desk", Folders: c.folders}}
		if got := l.changed(ofWhom(c.edits), c.follow); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}
