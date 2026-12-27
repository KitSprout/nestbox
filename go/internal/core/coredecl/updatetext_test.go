package coredecl

import (
	"bytes"
	"testing"

	"nestbox/internal/textfmt"
)

func TestUpdateRunAnswersInOneLineAndNamesWhereTheOutcomeShows(t *testing.T) {
	t.Parallel()
	var out, hints bytes.Buffer
	o := textfmt.New(&out, textfmt.Plain, 0)
	o.SetHints(textfmt.New(&hints, textfmt.Plain, 0))
	err := renderUpdateRun([]byte(`{"parts":[{"text":"Claude Code is being checked on the latest channel."},{"text":"nestbox is not checked (this build has no release key)."}]}`),
		o)
	if err != nil || out.String() != "Claude Code is being checked on the latest channel; nestbox is not checked (this build has no release key).\n" ||
		hints.String() != "\nNext: nestbox update\n" {
		t.Errorf("%v: %q %q", err, out.String(), hints.String())
	}
}
