package changes

import (
	"bytes"
	"strings"
	"testing"

	"nestbox/internal/textfmt"
)

// A folder's screen opens with the folder's line: its name, its path and
// the version of Claude Code its service runs, each left out when unknown.
func TestAFoldersScreenOpensWithItsNamePathAndClaudeCodeVersion(t *testing.T) {
	var b bytes.Buffer
	if err := renderShown([]byte(`{"folder":"entry","path":"/srv/entry","claude_version":"2.1.345","nestbox":[]}`),
		textfmt.New(&b, textfmt.Plain, 0)); err != nil {
		t.Fatal(err)
	}
	if first := strings.SplitN(b.String(), "\n", 2)[0]; first != "entry  /srv/entry  Claude Code 2.1.345" {
		t.Errorf("first line %q", first)
	}
	b.Reset()
	_ = renderShown([]byte(`{"folder":"web","nestbox":[]}`), textfmt.New(&b, textfmt.Plain, 0))
	if !strings.HasPrefix(b.String(), "web\n\nKEY  VALUE  LEVEL\n") {
		t.Errorf("a folder with nothing known %q", b.String())
	}
}
