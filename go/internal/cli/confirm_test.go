package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"nestbox/internal/api"
)

type typed = []func(string) string

func TestACommandThatCreatesAChangeAsksYesOrNoAndAppliesItOnYes(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res := w.run(true, typed{right}, "sample", "set", "web", "one")
	if res.code != 0 {
		t.Fatalf("exit %d: %s%s", res.code, res.out, res.err)
	}
	// The statement is short: one sentence, no id and no source, the
	// question on its own line, and the result line carries no id.
	if res.out != "Value one for sample web now.\nContinue? [y/N] The change is applied.\n" {
		t.Errorf("output %q", res.out)
	}
	lacks(t, "output", res.out, "Target:", "Source:", "Type ")
	if w.sample.Values()["web"] != "one" {
		t.Error("the change was not applied")
	}
}

func TestWithYesACommandStatesItsChangeAndDoesNotAsk(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res := w.run(true, nil, "sample", "set", "web", "one", "--yes")
	if res.code != 0 || res.out != "Value one for sample web now.\nThe change is applied.\n" || w.sample.Values()["web"] != "one" {
		t.Fatalf("exit %d, values %v, out %q %s", res.code, w.sample.Values(), res.out, res.err)
	}
	if res := w.run(false, nil, "sample", "set", "web", "two", "--yes"); res.code != api.ExitNotAllowed || w.sample.Values()["web"] != "one" {
		t.Fatalf("without a terminal: exit %d, values %v", res.code, w.sample.Values())
	}
	hasField(t, showText(t, `{"id":"chg-1","description":"Change chg-1","state":"applied","confirmed_by":"terminal (pid 7), by --yes"}`),
		"Confirmed by", "terminal, by --yes")
}

func TestYesIsReadInAnyCaseWidthAndSpacing(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{"y": "y\n", "yes": "yes\n", "upper case": "YES\n",
		"spaces": "  y \n", "full-width": toFullWidth("yes") + "\n", "ideographic": "\u3000y\u3000\n"} {
		w := newWarden(t)
		res := w.run(true, typed{say(strings.TrimSuffix(line, "\n"))}, "sample", "set", "web", "one")
		if res.code != 0 || w.sample.Values()["web"] != "one" {
			t.Errorf("%s: exit %d, values %v, out %q", name, res.code, w.sample.Values(), res.out)
		}
	}
}

func toFullWidth(s string) string {
	var b strings.Builder
	for _, r := range s {
		b.WriteRune(r + 0xFEE0)
	}
	return b.String()
}

func TestEnterEndOfInputOrAHalfLineCancelTheCommandsOwnChange(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]typed{"enter": {say("")}, "end of input": {}, "no newline": {noNewline},
		"no": {wrong}, "another word": {say("sure")}} {
		w := newWarden(t)
		res := w.run(true, in, "sample", "set", "web", "one")
		if res.code != 0 {
			t.Errorf("%s: exit %d: %s", name, res.code, res.err)
		}
		id := w.calls[len(w.calls)-1].Args
		var a struct{ ID string }
		_ = json.Unmarshal(id, &a)
		contains(t, name, res.out, "Nothing was changed.\n")
		lacks(t, name, res.out, "chg-")
		id = nil
		if got := w.stateOf(a.ID); got != "rejected" || len(w.sample.Values()) != 0 {
			t.Errorf("%s: state %q, values %v", name, got, w.sample.Values())
		}
	}
}

func TestAnInterruptOrHangupAtThePromptCancelsTheCommandsOwnChange(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	sig := make(chan os.Signal, 1)
	sig <- os.Interrupt
	res := runWith(t, w, w.h.W.Declarations(), true, typed{}, sig, "sample", "set", "web", "one")
	if res.code != 0 {
		t.Errorf("exit %d", res.code)
	}
	contains(t, "output", res.out, "\nNothing was changed.\n")
	if w.callsOf("changes_reject") != 1 || len(w.sample.Values()) != 0 {
		t.Errorf("rejects %d, values %v", w.callsOf("changes_reject"), w.sample.Values())
	}
}

func TestChangesConfirmAsksTheSameQuestionAndAppliesTheChangeOnYes(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	id := w.pendingChange("web", "one")
	res := w.run(true, typed{right}, "changes", "confirm", id)
	if res.code != 0 {
		t.Fatalf("exit %d: %s%s", res.code, res.out, res.err)
	}
	contains(t, "output", res.out, "Value one for sample web now.\nAsked by the terminal", "Continue? [y/N] The change is applied.\n")
	if w.callsOf("changes_statement") != 1 || w.sample.Values()["web"] != "one" {
		t.Errorf("displays %d, values %v", w.callsOf("changes_statement"), w.sample.Values())
	}
}

func TestChangesConfirmLeavesTheChangePendingUnlessTheAnswerIsYes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		in   typed
		code int
	}{"enter": {typed{say("")}, 0}, "end of input": {typed{}, 0}, "no": {typed{wrong}, 0}} {
		w := newWarden(t)
		id := w.pendingChange("web", "one")
		res := w.run(true, tc.in, "changes", "confirm", id)
		if res.code != tc.code {
			t.Errorf("%s: exit %d, want %d", name, res.code, tc.code)
		}
		contains(t, name, res.out, "Not confirmed; the change is still pending. To refuse it: nestbox changes reject "+id+"\n")
		if w.stateOf(id) != "pending" || w.callsOf("changes_reject") != 0 {
			t.Errorf("%s: state %q, %d rejects", name, w.stateOf(id), w.callsOf("changes_reject"))
		}
	}
	w := newWarden(t)
	id := w.pendingChange("web", "one")
	sig := make(chan os.Signal, 1)
	sig <- os.Interrupt
	res := runWith(t, w, w.h.W.Declarations(), true, typed{}, sig, "changes", "confirm", id)
	if res.code != 0 || w.stateOf(id) != "pending" {
		t.Errorf("interrupt: exit %d, state %q", res.code, w.stateOf(id))
	}
}

func TestChangesConfirmWithoutARealTerminalPromptsForNothing(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	id := w.pendingChange("web", "one")
	res := w.run(false, typed{right}, "changes", "confirm", id)
	if res.code != api.ExitNotAllowed {
		t.Errorf("exit %d, want 3", res.code)
	}
	lacks(t, "output", res.out, "[y/N]")
	w.asSession()
	if res = w.run(true, typed{right}, "changes", "confirm", id); res.code != api.ExitNotAllowed {
		t.Errorf("run by a session: exit %d, want 3", res.code)
	}
	if w.stateOf(id) != "pending" {
		t.Error("the change moved")
	}
}

func TestChangesConfirmOfAnEndedOrUnknownChangeSaysSo(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	if res := w.run(true, nil, "changes", "confirm", "chg-NONE"); res.code != api.ExitError {
		t.Errorf("unknown: exit %d", res.code)
	}
	id := w.pendingChange("web", "one")
	w.run(true, nil, "changes", "reject", id)
	res := w.run(true, nil, "changes", "confirm", id)
	if res.code != api.ExitError {
		t.Errorf("rejected: exit %d", res.code)
	}
	contains(t, "message", res.err, "is not pending")
}

func TestALostConfirmationReplyIsFollowedByReadingTheState(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	w.lose["changes_confirm"] = 1
	res := w.run(true, typed{right}, "sample", "set", "web", "one")
	if res.code != 0 {
		t.Errorf("exit %d: %s", res.code, res.err)
	}
	contains(t, "output", res.out, " applied.")
	if w.callsOf("changes_status") != 1 || w.callsOf("changes_statement") != 0 || w.callsOf("changes_confirm") != 1 {
		t.Errorf("status %d, display %d, confirm %d: the state is read once, with no new question, and the confirmation not sent again",
			w.callsOf("changes_status"), w.callsOf("changes_statement"), w.callsOf("changes_confirm"))
	}
}

func TestALostReplyWithNoStateToReadIsAnUnknownResult(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	w.lose["changes_confirm"] = 1
	w.lose["changes_status"] = 1
	res := w.run(true, typed{right}, "sample", "set", "web", "one")
	if res.code != api.ExitError {
		t.Errorf("exit %d, want 1", res.code)
	}
	contains(t, "output", res.out, "Not known whether chg-", "run 'nestbox changes show chg-")
}

func TestARequestNotSentIsSentOnceMore(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	w.skip["changes_confirm"] = 1
	res := w.run(true, typed{right}, "sample", "set", "web", "one")
	if res.code != 0 || w.callsOf("changes_confirm") != 2 {
		t.Errorf("exit %d, %d confirm calls", res.code, w.callsOf("changes_confirm"))
	}
	w = newWarden(t)
	w.skip["changes_confirm"] = 2
	res = w.run(true, typed{right}, "sample", "set", "web", "one")
	if res.code == 0 || w.callsOf("changes_confirm") != 2 {
		t.Errorf("a request not sent twice: exit %d, %d confirm calls", res.code, w.callsOf("changes_confirm"))
	}
}

func TestACancelWhoseReplyWasLostIsToldFromTheState(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	w.lose["changes_reject"] = 1
	res := w.run(true, typed{say("")}, "sample", "set", "web", "one")
	if res.code != 0 {
		t.Errorf("exit %d: %s", res.code, res.err)
	}
	contains(t, "output", res.out, "Nothing was changed.")
	w = newWarden(t)
	w.lose["changes_reject"] = 1
	w.lose["changes_status"] = 1
	res = w.run(true, typed{say("")}, "sample", "set", "web", "one")
	if res.code != api.ExitError {
		t.Errorf("exit %d", res.code)
	}
	contains(t, "output", res.out, "Not known whether chg-", "was cancelled; run 'nestbox changes show chg-")
}

func TestAConfirmedChangeThatFailsToApplyIsReportedAsStillBeingApplied(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res := w.run(true, typed{right}, "sample", "set", "web", "broken")
	if res.code != api.ExitOK {
		t.Errorf("exit %d, want 0: a change still being applied is not a failure", res.code)
	}
	contains(t, "output", res.out, " is still being applied; run 'nestbox changes show chg-")
	if len(w.sample.Values()) != 0 {
		t.Error("applied despite the failure")
	}
	w.h.Advance(31 * 1e9)
	if w.sample.Values()["web"] != "broken" {
		t.Errorf("the retry did not apply it: %v", w.sample.Values())
	}
}

func TestChangesRevertAsksTheQuestionToo(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	w.run(true, typed{right}, "sample", "set", "web", "one")
	var id string
	for _, f := range strings.Fields(w.run(false, nil, "changes", "--all").out) {
		if strings.HasPrefix(f, "chg-") {
			id = f
		}
	}
	res := w.run(true, typed{right}, "changes", "revert", id)
	if res.code != 0 {
		t.Fatalf("exit %d: %s%s", res.code, res.out, res.err)
	}
	contains(t, "output", res.out, ", undoing "+id+".\nContinue? [y/N] The change is applied.")
	if got := w.sample.Values()["web"]; got != "" {
		t.Errorf("the value is %q after the revert", got)
	}
	if res = w.run(true, nil, "changes", "revert", "chg-NONE"); res.code != api.ExitError {
		t.Errorf("revert of an unknown change exits %d", res.code)
	}
}

func TestTheQuestionWithJSONKeepsStandardOutputToTheAnswer(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res := w.run(true, typed{right}, "sample", "set", "web", "one", "--json")
	if res.code != 0 {
		t.Fatalf("exit %d: %s", res.code, res.err)
	}
	contains(t, "standard error", res.err, "Value one for sample web now.\nContinue? [y/N] ")
	var s struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(res.out), &s); err != nil || s.State != "applied" {
		t.Errorf("standard output %q (%v)", res.out, err)
	}
}

// Whatever becomes of the change, --json gives one object: the line a person
// reads with the change's id and state, or the error.
func TestEveryEndOfAChangeIsAnObjectWithJSON(t *testing.T) {
	t.Parallel()
	type end struct {
		Schema            int
		Host, Message, ID string
		State             string
		Error             *struct {
			Code, Message string
			Exit          int
		}
	}
	for name, c := range map[string]struct {
		typed       typed
		prepare     func(*warden)
		state, code string
	}{
		"applied":         {typed: typed{right}, state: "applied"},
		"cancelled":       {typed: typed{say("")}, state: "rejected"},
		"cancel lost":     {typed: typed{say("")}, prepare: func(w *warden) { w.lose["changes_reject"] = 1 }, state: "rejected"},
		"confirm lost":    {typed: typed{right}, prepare: func(w *warden) { w.lose["changes_confirm"] = 1 }, state: "applied"},
		"cancel unknown":  {typed: typed{say("")}, prepare: func(w *warden) { w.lose["changes_reject"], w.lose["changes_status"] = 1, 1 }, code: "change_outcome_unknown"},
		"confirm unknown": {typed: typed{right}, prepare: func(w *warden) { w.lose["changes_confirm"], w.lose["changes_status"] = 1, 1 }, code: "change_outcome_unknown"},
	} {
		w := newWarden(t)
		if c.prepare != nil {
			c.prepare(w)
		}
		res := w.run(true, c.typed, "sample", "set", "web", "one", "--json")
		var got end
		if err := json.Unmarshal([]byte(res.out), &got); err != nil {
			t.Errorf("%s: %v: %q", name, err, res.out)
			continue
		}
		if c.code != "" {
			if res.code != api.ExitError || got.Error == nil || got.Error.Code != c.code || got.Error.Exit != res.code || got.Error.Message == "" || got.Schema != 0 {
				t.Errorf("%s: exit %d, %s", name, res.code, res.out)
			}
			continue
		}
		if res.code != 0 || got.Error != nil || got.State != c.state || !strings.HasPrefix(got.ID, "chg-") || got.Message == "" || got.Schema != 2 || got.Host == "" {
			t.Errorf("%s: exit %d, %s", name, res.code, res.out)
		}
	}
	w := newWarden(t)
	id := w.pendingChange("web", "one")
	res := w.run(true, typed{say("")}, "changes", "confirm", id, "--json")
	var got end
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || got.State != "pending" || got.ID != id || got.Message == "" {
		t.Errorf("left pending: %v: %q", err, res.out)
	}
	res = w.run(true, nil, "changes", "reject", id, "--json")
	got = end{}
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || res.code != 0 || got.Message == "" || got.Host == "" || got.Schema != 2 {
		t.Errorf("rejected: exit %d, %v: %q", res.code, err, res.out)
	}
}
