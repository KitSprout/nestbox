package core_test

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

// sql runs statements on the database of the kind's warden.
func (k *modeKind) sql(t *testing.T, statements ...string) {
	t.Helper()
	if err := k.c.Tx(func(tx *store.Tx) error {
		for _, s := range statements {
			if _, err := tx.Exec(s); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// noRowsWritten has no row of a change written, nor written anew, until rowsWritten.
func (k *modeKind) noRowsWritten(t *testing.T) {
	t.Helper()
	k.sql(t, `CREATE TRIGGER no_insert BEFORE INSERT ON changes BEGIN SELECT RAISE(FAIL, 'no row'); END`,
		`CREATE TRIGGER no_update BEFORE UPDATE ON changes BEGIN SELECT RAISE(FAIL, 'no row'); END`)
}

func (k *modeKind) rowsWritten(t *testing.T) {
	t.Helper()
	k.sql(t, `DROP TRIGGER no_insert`, `DROP TRIGGER no_update`)
}

// On a full disk a change is refused whoever asks, before anything is made of it: neither
// then nor once there is room again. The answer names the disk.
func TestAChangeThatCannotBeRecordedIsRefusedAndNeverMade(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("plan ", 40_000) // more than the pages that the database has free
	for name, ask := range map[string]func(h *coretest.Harness) api.Response{
		"at once, at a terminal": func(h *coretest.Harness) api.Response {
			return h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: atOnce("web", big)})
		},
		"with a question, at a terminal": func(h *coretest.Harness) api.Response {
			return h.Call(coretest.Terminal(), true, coredecl.OpPropose, proposeArgs("web", big))
		},
		"in a session": func(h *coretest.Harness) api.Response {
			return h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", big))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := newModeKind()
			h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
			waits := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
			k.sql(t, `PRAGMA max_page_count = 1`) // that is: no more than it has now
			r := ask(h)
			if r.OK || r.Error.Code != change.CodeNotRecorded || r.Error.Exit != api.ExitError ||
				!strings.Contains(r.Error.Message, "Nothing was changed: the disk that holds ") || !strings.Contains(r.Error.Message, "nestbox.db is full") ||
				!strings.Contains(r.Error.Error(), "Make room on it") {
				t.Errorf("the answer: %+v", r.Error)
			}
			k.sql(t, `PRAGMA max_page_count = 1000000`)
			h.Advance(10 * time.Minute)
			if k.applies != 0 {
				t.Errorf("it was made all the same, %d times", k.applies)
			}
			recs, err := k.c.Changes().Records()
			if err != nil || len(recs) != 1 || recs[0].ID != waits.ID || recs[0].State != "pending" {
				t.Errorf("the changes: %+v, %v", recs, err)
			}
		})
	}
}

// A yes or a no that cannot be recorded is refused too, and the change waits on.
func TestAnAnswerThatCannotBeRecordedLeavesTheChangeWaiting(t *testing.T) {
	t.Parallel()
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, proposeArgs("web", "plan")))
	k.noRowsWritten(t)
	for op, args := range map[string]any{coredecl.OpConfirm: change.ConfirmArgs{ID: p.ID}, coredecl.OpReject: change.IDArgs{ID: p.ID}} {
		if r := h.Call(coretest.Terminal(), true, op, args); r.OK || r.Error.Code != change.CodeNotRecorded || !strings.Contains(r.Error.Message, p.ID+" could not be recorded") {
			t.Errorf("%s: %+v", op, r)
		}
	}
	k.rowsWritten(t)
	h.Advance(10 * time.Minute)
	if k.applies != 0 || len(k.ended) != 0 {
		t.Errorf("made %d times, ended %q", k.applies, k.ended)
	}
	var st change.StateReply
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID}), &st)
	if st.State != "applied" || k.modes["web"] != "plan" {
		t.Errorf("the yes given again: %+v, %q", st, k.modes["web"])
	}
}

// The end of a change that was made cannot be refused. Its row is written once that can be,
// and before that of any later change, so the next warden never makes it once more.
func TestTheEndOfAChangeIsRecordedOnceThatCanBe(t *testing.T) {
	t.Parallel()
	for name, meanwhile := range map[string]func(t *testing.T, h *coretest.Harness) (mode string, applies int){
		"by itself": func(_ *testing.T, h *coretest.Harness) (string, int) {
			h.Advance(time.Minute)
			return "plan", 1
		},
		"with a later change": func(t *testing.T, h *coretest.Harness) (string, int) {
			mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: atOnce("web", "acceptEdits")}))
			return "acceptEdits", 2
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := newModeKind()
			h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
			k.sql(t, `CREATE TRIGGER no_update BEFORE UPDATE ON changes BEGIN SELECT RAISE(FAIL, 'no row'); END`)
			p := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: atOnce("web", "plan")}))
			if p.State != "applied" || k.applies != 1 {
				t.Errorf("%+v, made %d times", p, k.applies)
			}
			var st change.StateReply
			if h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st); st.State != "applied" {
				t.Errorf("asked for while its row is owed: %+v", st)
			}
			k.sql(t, `DROP TRIGGER no_update`)
			mode, applies := meanwhile(t, h)
			h.Restart()
			h.Advance(time.Minute)
			if k.modes["web"] != mode || k.applies != applies {
				t.Errorf("under the next warden: %q, made %d times; want %q, %d", k.modes["web"], k.applies, mode, applies)
			}
		})
	}
}
