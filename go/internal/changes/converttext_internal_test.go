package changes

import "testing"

// The one text of a change of before is what a session was given where that still
// waits for its yes, else what a terminal asks; the one line ends before the colon
// that introduced a Claude Code setting's changed lines.
func TestAChangeOfBeforeKeepsTheTextItWasShownWith(t *testing.T) {
	const labels = "Change chg-A\nTarget: f\nChange: remove cleanupPeriodDays:\n-{\n-  \"cleanupPeriodDays\": 30\n-}\nSource: the terminal\n"
	for _, c := range []struct {
		description, statement string
		shown                  bool
		what, text             string
	}{
		{labels, "Remove it.", false, "remove cleanupPeriodDays", "Remove it."},
		{labels, "Remove it.", true, "remove cleanupPeriodDays", labels[:len(labels)-1]},
		{labels, "", false, "remove cleanupPeriodDays", labels[:len(labels)-1]},
		{"Change chg-A\nChange: usage.interval: \"10m\" -> \"25m\"\n", "Set it?", false, `usage.interval: "10m" -> "25m"`, "Set it?"},
	} {
		if what, text := textNow(c.description, c.statement, c.shown); what != c.what || text != c.text {
			t.Errorf("%q with\n%s\nwant %q with\n%s", what, text, c.what, c.text)
		}
	}
	for source, want := range map[string]bool{"terminal": true, "terminal, reverting chg-A": true, "terminal/entry/1": false, "studio/entry/2": false, "the entry's session, reverting chg-A": false} {
		if ofTerminal(source) != want {
			t.Errorf("%q is a terminal: %v", source, !want)
		}
	}
}
