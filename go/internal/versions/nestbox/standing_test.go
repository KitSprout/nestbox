package nestbox

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/versions/choice"
)

// The rows as nestbox 0.4.1 wrote them: a release waited for the user, who had
// asked for it, and then an install brought it.
func TestWhatTheVersionBeforeLeftOfAWaitingReleaseIsClosed(t *testing.T) {
	t.Parallel()
	asked := `{"type":"session","folder":"a","session":"cse_1","address":"box/a/2","before":{"forced":"1.0.0","opts":{"no_trial":true}}}`
	var by standingBy
	if err := json.Unmarshal([]byte(asked), &by); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(by); string(b) != asked {
		t.Errorf("read and written again: %s", b)
	}
	for _, c := range []struct {
		name, by, forced string
		opts             coredecl.UpdateArgs
	}{
		{"with what was asked before", asked, "1.0.0", coredecl.UpdateArgs{NoTrial: true}},
		{"nothing before", `{"type":"terminal"}`, "", coredecl.UpdateArgs{}},
		{"not readable", `{"type":`, "", coredecl.UpdateArgs{}},
		{"not readable as a whole", `{"type":5,"before":{"forced":"1.0.0","opts":{"no_trial":true}}}`, "", coredecl.UpdateArgs{}},
		{"none stands", "", "1.1.0", coredecl.UpdateArgs{Now: true}},
	} {
		e := newEnv(t, setup{version: "1.1.0", update: "nestbox = \"off\"\n"})
		i := info("1.1.0", "1.1.0", "1.0.0")
		e.m.conversionFound(&choice.Conversion{Target: releases.Contents{Release: releases.Release{Version: "1.1.0"}, Info: &i}})
		err := e.w.c.Tx(func(tx *store.Tx) error {
			_, err := tx.Exec(`UPDATE selfupdate_state SET last_check_at = 1796115600, last_outcome = 'waiting', last_found = '1.1.0',
				waiting = '1.1.0 1.1.0', forced = '1.1.0', forced_now = 1, forced_by = ?`, c.by)
			return err
		})
		e.Settle()
		if err != nil || e.waits() != "1.1.0" {
			t.Fatalf("%s: %v, waits %q", c.name, err, e.waits())
		}
		e.Restart()
		if e.waits() != "" {
			t.Errorf("%s: the notice stays open for %s", c.name, e.waits())
		}
		var u coredecl.UpdateReply
		e.Decode(e.Call(coretest.Terminal(), false, coredecl.OpUpdate, nil), &u)
		if b, _ := json.Marshal(u); strings.Contains(string(b), "waiting") || u.Parts[0].Row.State != "up to date" {
			t.Errorf("%s: shown as %s", c.name, b)
		}
		e.m.st = state{}
		if err := e.m.load(); err != nil {
			t.Fatal(err)
		}
		if s := e.m.st; s.Waiting != "" || s.ForcedBy != "" || s.Forced != c.forced || s.Opts != c.opts {
			t.Errorf("%s: the state is %+v", c.name, s)
		}
	}
}
