package releases

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReleaseInfoIsReadLeniently(t *testing.T) {
	b, err := json.Marshal(Declared("0.4.1", "2.1.300"))
	if err != nil {
		t.Fatal(err)
	}
	i, err := ParseInfo(b, "0.4.1")
	if err != nil || !reflect.DeepEqual(i, Declared("0.4.1", "2.1.300")) {
		t.Fatalf("%+v, %v", i, err)
	}
	later := `{"schema":1,"version":"0.5.0","minimum_compatible":"0.5.0","converts_from":"0.4.1","reads":{"database":2,"new":7},
		"files":{"linux-amd64":"nestbox_0.5.0_linux_amd64","plan9-mips":"x"},"more":{"a":[1]}}`
	if i, err := ParseInfo([]byte(later), "0.5.0"); err != nil || i.Files["linux-amd64"] != "nestbox_0.5.0_linux_amd64" ||
		i.ClaudeMinimum != "" || i.Reads["database"] != 2 {
		t.Errorf("%+v, %v", i, err)
	}
	for what, c := range map[string]struct{ from, to string }{
		"another version":     {`"version":"0.5.0"`, `"version":"0.5.1"`},
		"another schema":      {`"schema":1`, `"schema":2`},
		"no minimum":          {`"minimum_compatible":"0.5.0",`, ``},
		"a minimum with a v":  {`"converts_from":"0.4.1"`, `"converts_from":"v0.4.1"`},
		"a path as a file":    {`"nestbox_0.5.0_linux_amd64"`, `"../nestbox"`},
		"a wrong Claude Code": {`"more":{"a":[1]}`, `"claude_minimum":"new"`},
		"no formats":          {`"reads":{"database":2,"new":7},`, ``},
		"not JSON":            {`{"schema"`, `"schema"`},
		"too long":            {`"more":{"a":[1]}`, `"more":"` + strings.Repeat("x", capInfo) + `"`},
	} {
		text := strings.Replace(later, c.from, c.to, 1)
		if text == later {
			t.Fatalf("%s changes nothing", what)
		}
		if i, err := ParseInfo([]byte(text), "0.5.0"); err == nil {
			t.Errorf("%s is read as %+v", what, i)
		}
	}
}
