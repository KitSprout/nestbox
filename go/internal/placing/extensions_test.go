package placing

import (
	"strings"
	"testing"

	"nestbox/internal/switchlog"
)

func TestTheLineOfAnExtensionThatRestsSaysWhatBringsItBack(t *testing.T) {
	x := Resting{Extension: switchlog.Extension{Name: "feeds", Version: "1.4.0", Problems: []string{"p"}}}
	for to, want := range map[string]string{
		"0.5.0": "feeds 1.4.0 cannot run until it is updated: p. nestbox updates it after the switch, if a version that fits is out.",
		"0.4.1": "feeds 1.4.0 cannot run until it is updated: p. Then run 'nestbox extensions update feeds'.", // which does not do so itself
	} {
		if got := x.Line(to); got != want {
			t.Errorf("to %s: %s", to, got)
		}
	}
	x.Folder = "~/feeds"
	if got := x.Line("0.5.0"); !strings.HasSuffix(got, "Its files are in ~/feeds; change them there.") {
		t.Errorf("from a folder: %s", got)
	}
}
