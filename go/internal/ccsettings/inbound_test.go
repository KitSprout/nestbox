package ccsettings

import (
	"encoding/json"
	"testing"
)

func TestAFoldersCrossSessionInboundCountsOnlyWhereItIsStricter(t *testing.T) {
	at := func(scope Scope, v string) Setting {
		return Setting{Path: inboundKey, Value: json.RawMessage(`"` + v + `"`), File: File{Scope: scope, Path: scope.String()}}
	}
	for name, c := range map[string]struct {
		set            []Setting
		value, ignored string
		from           Scope
	}{
		"a folder's accept alone has no effect":   {[]Setting{at(Shared, "accept")}, "", "accept", 0},
		"a folder's refuse counts":                {[]Setting{at(Shared, "refuse")}, "refuse", "", Shared},
		"the service file's accept is in effect":  {[]Setting{at(Service, "accept"), at(Shared, "accept")}, "accept", "accept", Service},
		"a stricter folder wins over the user's":  {[]Setting{at(Local, "hold"), at(User, "accept")}, "hold", "", Local},
		"a looser folder loses to the user's":     {[]Setting{at(Local, "accept"), at(User, "hold")}, "hold", "accept", User},
		"managed counts before the service file":  {[]Setting{at(Managed, "refuse"), at(Service, "accept")}, "refuse", "", Managed},
		"a value Claude Code does not know holds": {[]Setting{at(Shared, "maybe"), at(User, "accept")}, "maybe", "", Shared},
	} {
		s, ignored, ok := inboundOf(c.set)
		var v string
		_ = json.Unmarshal(s.Value, &v)
		got := ""
		if ignored != nil {
			got = ignored.Value
		}
		if ok != (c.value != "") || v != c.value || s.File.Scope != c.from || got != c.ignored {
			t.Errorf("%s: %q from %v, ignored %q", name, v, s.File.Scope, got)
		}
	}
}
