package claudecli

import (
	"context"
	"maps"
	"testing"
)

// agentsJSON is what `claude agents --json` of 2.1.352 printed on 2026-12-25,
// ids and names made up.
const agentsJSON = `[
 {"pid":4242,"cwd":"/srv/web","kind":"interactive","startedAt":1798203600000,"sessionId":"0b7e2c1a-0000-4000-8000-000000000001","name":"web-1","status":"busy"},
 {"pid":4243,"cwd":"/srv/web","kind":"interactive","startedAt":1798203600000,"sessionId":"0b7e2c1a-0000-4000-8000-000000000002","name":"web-2","status":"idle"},
 {"pid":4244,"cwd":"/srv/web","kind":"interactive","startedAt":1798203600000,"status":"waiting","waitingFor":"input needed"},
 {"pid":4245,"cwd":"/srv/web","kind":"interactive","startedAt":1798203600000,"status":"something new"},
 {"pid":4246,"cwd":"/srv/web","kind":"interactive","startedAt":1798203600000},
 {"id":"0b7e2c1a","cwd":"/srv/web","kind":"background","startedAt":1798203600000,"state":"stopped"}
]`

func TestSessionsAreReadWithWhatEachDoes(t *testing.T) {
	c := newTestCLI(t, fakeControl{Agents: agentsJSON})
	got, err := c.Sessions(context.Background())
	want := map[int]string{4242: SessionBusy, 4243: SessionIdle, 4244: SessionWaiting, 4245: "something new", 4246: ""}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("%v %v, want %v: a status is given as printed, a session without a process left out", got, err, want)
	}
}

func TestSessionsOfAClaudeCodeWithoutTheListAreAnError(t *testing.T) {
	for name, printed := range map[string]string{"no such command": "", "not JSON": "No sessions.", "another form": `{"sessions":[]}`} {
		if got, err := newTestCLI(t, fakeControl{Agents: printed}).Sessions(context.Background()); err == nil {
			t.Errorf("%s: %v and no error", name, got)
		}
	}
	if got, err := newTestCLI(t, fakeControl{Agents: "[]"}).Sessions(context.Background()); err != nil || len(got) != 0 {
		t.Errorf("no sessions: %v %v", got, err)
	}
}
