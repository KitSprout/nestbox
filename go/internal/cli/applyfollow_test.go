package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
)

// slowApply answers a confirmation with the state applying and then answers
// each state read with the next scripted state, the last one for ever.
type slowApply struct {
	*warden
	states []string
	reads  int
}

func (s *slowApply) Call(req api.Request) (api.Response, error) {
	switch req.Op {
	case opConfirm:
		if _, err := s.warden.Call(req); err != nil {
			return api.Response{}, err
		}
		return s.reply(req, "applying")
	case opStatus:
		i := s.reads
		if i >= len(s.states) {
			i = len(s.states) - 1
		}
		s.reads++
		return s.reply(req, s.states[i])
	}
	return s.warden.Call(req)
}

func (s *slowApply) reply(req api.Request, state string) (api.Response, error) {
	var a idArgs
	_ = json.Unmarshal(req.Args, &a)
	if req.Op == opConfirm {
		var c confirmArgs
		_ = json.Unmarshal(req.Args, &c)
		a.ID = c.ID
	}
	return api.Reply(map[string]any{"id": a.ID, "state": state, "reason": "it broke"})
}

// followed runs changes confirm with a fake clock a helper keeps moving.
func followed(t *testing.T, states []string, extra ...string) (result, *slowApply) {
	t.Helper()
	return followedScaled(t, states, 0, extra...)
}

func followedScaled(t *testing.T, states []string, scale float64, extra ...string) (result, *slowApply) {
	t.Helper()
	w := newWarden(t)
	id := w.pendingChange("web", "one")
	c := &slowApply{warden: w, states: states}
	clk, stop := clocktest.Pumped()
	var out, errOut safeBuffer
	env := console.Env{Decls: w.h.W.Declarations(), Client: c, Stdin: &typist{out: &out, err: &errOut, lines: typed{right}},
		Stdout: &out, Stderr: &errOut, Terminal: true, Zone: time.UTC, Clock: clk, FollowScale: scale}
	code := Run(env, append([]string{"changes", "confirm", id}, extra...))
	stop()
	return result{code, out.String(), errOut.String()}, c
}

func TestAConfirmedChangeStillBeingAppliedIsFollowedToItsEnd(t *testing.T) {
	t.Parallel()
	res, c := followed(t, []string{"applying", "applying", "applied"})
	if res.code != 0 || !strings.HasSuffix(res.out, "The change is applied.\n") || strings.Contains(res.out, "being applied") {
		t.Errorf("%+v", res)
	}
	if c.reads != 3 {
		t.Errorf("%d state reads, want 3", c.reads)
	}
}

func TestAConfirmedChangeThatFailsWhileBeingAppliedExitsWithTheFailure(t *testing.T) {
	t.Parallel()
	res, _ := followed(t, []string{"applying", "failed"})
	if res.code == 0 || !strings.Contains(res.out, "failed") {
		t.Errorf("%+v", res)
	}
}

func TestAConfirmedChangeStillApplyingWhenTheWaitEndsSaysSoAndIsNotAFailure(t *testing.T) {
	t.Parallel()
	res, _ := followed(t, []string{"applying"})
	if res.code != 0 || !strings.Contains(res.out, " is still being applied; run 'nestbox changes show chg-") {
		t.Errorf("%+v", res)
	}
}

func TestTheJSONOfAFollowedChangeIsItsFinalState(t *testing.T) {
	t.Parallel()
	res, _ := followed(t, []string{"applying", "applied"}, "--json")
	if res.code != 0 || !strings.Contains(res.out, `"applied"`) {
		t.Errorf("%+v", res)
	}
}

func TestTheWaitForAChangeStillBeingAppliedFollowsTheScaleOfATestBuild(t *testing.T) {
	t.Parallel()
	_, full := followedScaled(t, []string{"applying"}, 0)
	_, short := followedScaled(t, []string{"applying"}, 0.1)
	if short.reads*5 > full.reads || short.reads == 0 {
		t.Errorf("reads: %d with the scale 0.1, %d without", short.reads, full.reads)
	}
}
