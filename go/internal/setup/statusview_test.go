package setup

import (
	"encoding/json"
	"slices"
	"testing"
)

// The warden that install asks can be the one of the version before, whose status has
// other names.
func TestTheStatusOfEitherVersionIsRead(t *testing.T) {
	for name, text := range map[string]string{
		"now":  `{"host":{"nestbox":{"version":"1.1.0"}},"folders":[{"folder":"entry","state":"online"},{"folder":"web","state":"down","reason":"exit 1"}]}`,
		"then": `{"host":{"nestbox_version":"1.1.0"},"folders":[{"short":"entry","state":"online"},{"short":"web","state":"down","reason":"exit 1"}]}`,
	} {
		var v statusView
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			t.Fatal(err)
		}
		if v.version() != "1.1.0" || !slices.Equal(onlineIn(v), []string{"entry"}) {
			t.Errorf("%s: %q, online %q", name, v.version(), onlineIn(v))
		}
		if off := notOnline(v, []string{"entry", "web", "gone"}); len(off) != 1 || off[0].Folder != "web" {
			t.Errorf("%s: not online %+v", name, off)
		}
	}
}
