package sessions_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/sessions"
	"nestbox/internal/sessions/history"
	"nestbox/internal/store"
)

// begun is a session of web that was begun under the account and has its title.
func (w *world) begun(id, account, title string) map[string]string {
	w.t.Helper()
	local := "local-" + id
	lines := []string{titleLine(title), userLine}
	if account != "" {
		lines = append(lines, ownerLine(local, account))
	}
	p := map[string]string{"transcript_path": w.transcript(local, lines...), "session_id": local, "reason": "other"}
	w.Signal("web", id, "SessionStart", p)
	return p
}

// idsOf are the ids that an answer lists, in the order of their names.
func idsOf(l listing) string {
	var out []string
	for _, e := range l.Sessions {
		out = append(out, e.ID)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// stored is every row of the sessions and of their history, as one text.
func (w *world) stored() string {
	w.t.Helper()
	var out strings.Builder
	if err := w.v.c.Tx(func(tx *store.Tx) error {
		for _, q := range []string{`SELECT id || state || title || organization || ended || turns_of FROM
				(SELECT *, json_extract(track, '$.Turns') AS turns_of FROM sessions) ORDER BY id`,
			`SELECT id || session || at || title || state FROM sessions_history ORDER BY id`} {
			rows, err := tx.Query(q)
			if err != nil {
				return err
			}
			for rows.Next() {
				var s *string
				if err := rows.Scan(&s); err != nil {
					return err
				}
				fmt.Fprintln(&out, plain(s))
			}
			if err := rows.Close(); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		w.t.Fatal(err)
	}
	return out.String()
}

func TestTheSessionsOfTheAccountInUseAreShownAndTheOthersCountedAndKept(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.begun("cse_a", "acme", "alpha report")
	w.Signal("web", "cse_a2", "SessionEnd", w.begun("cse_a2", "acme", "alpha two"))
	w.begun("cse_b", "other", "beta report")
	w.begun("cse_n", "", "nobody's report")
	w.Advance(10 * time.Minute) // a look of the history
	before := w.stored()

	check := func(when string, list, search, report, hist string, listLeft, searchLeft, reportLeft, histLeft int) {
		t.Helper()
		for _, c := range []struct {
			what string
			args sessions.ListArgs
			want string
			left int
		}{{"list", sessions.ListArgs{}, list, listLeft}, {"list of the folder", sessions.ListArgs{Folder: "web"}, list, listLeft},
			{"list of another folder", sessions.ListArgs{Folder: "docs"}, "", 0},
			{"search", sessions.ListArgs{All: true}, search, searchLeft},
			{"search by title", sessions.ListArgs{Title: "Report"}, report, reportLeft}} {
			got := w.query(c.args)
			if idsOf(got) != c.want || got.OfOtherAccounts != c.left || got.Total != len(got.Sessions) {
				t.Errorf("%s, %s: %q and %d left out of %d, want %q and %d", when, c.what, idsOf(got), got.OfOtherAccounts, got.Total, c.want, c.left)
			}
		}
		rep := w.history(history.Args{})
		var ids []string
		for _, r := range rep.Records {
			ids = append(ids, r.ID)
		}
		slices.Sort(ids)
		if got := strings.Join(ids, " "); got != hist || rep.OfOtherAccounts != histLeft || rep.Total != len(ids) {
			t.Errorf("%s, history: %q and %d left out, want %q and %d", when, got, rep.OfOtherAccounts, hist, histLeft)
		}
		b, _ := json.Marshal(w.c.Status().Folders["web"]["sessions"].Value)
		for _, id := range []string{"cse_a", "cse_b", "cse_n"} {
			if strings.Contains(string(b), `"`+id+`"`) != slices.Contains(strings.Fields(list), id) {
				t.Errorf("%s, status: %s", when, b)
			}
		}
	}
	const all, active = "cse_a cse_a2 cse_b cse_n", "cse_a cse_b cse_n"
	check("no account is known", active, all, "cse_a cse_b cse_n", all, 0, 0, 0, 0)
	w.inUse("acme")
	w.Settle()
	check("the first", "cse_a cse_n", "cse_a cse_a2 cse_n", "cse_a cse_n", "cse_a cse_a2 cse_n", 1, 1, 1, 1)
	w.inUse("other")
	w.Settle()
	check("the other", "cse_b cse_n", "cse_b cse_n", "cse_b cse_n", "cse_b cse_n", 1, 2, 1, 2)
	w.inUse("a third")
	w.Settle()
	check("a third", "cse_n", "cse_n", "cse_n", "cse_n", 2, 3, 2, 3)
	w.inUse("acme")
	w.Settle()
	check("the first again", "cse_a cse_n", "cse_a cse_a2 cse_n", "cse_a cse_n", "cse_a cse_a2 cse_n", 1, 1, 1, 1)
	if after := w.stored(); after != before {
		t.Errorf("stored before:\n%safter:\n%s", before, after)
	}

	// The limit cuts what is shown alone.
	if got := w.query(sessions.ListArgs{All: true, Limit: 2}); len(got.Sessions) != 2 || got.Total != 3 || !got.Truncated || got.OfOtherAccounts != 1 {
		t.Errorf("cut: %+v", got.ListReply)
	}
	if rep := w.history(history.Args{Limit: 1}); len(rep.Records) != 1 || rep.Total != 3 || !rep.Truncated || rep.OfOtherAccounts != 1 {
		t.Errorf("the history cut: %+v", rep)
	}
	if rep := w.history(history.Args{AddressOrID: "cse_b"}); len(rep.Records) != 0 || rep.OfOtherAccounts != 1 {
		t.Errorf("the history of one that is not shown: %+v", rep)
	}
}

func TestASessionOfAnotherAccountIsNotFoundWithTheReason(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.begun("cse_a", "acme", "alpha secret")
	w.begun("cse_b", "other", "beta")
	w.inUse("other")
	w.Settle()
	for _, name := range []string{"box/web/1", "cse_a"} {
		r := w.Call(coretest.Terminal(), true, sessions.OpList, sessions.ListArgs{AddressOrID: name})
		if r.OK || r.Error.Code != api.CodeNotFound || r.Error.Message != fmt.Sprintf("The session %q belongs to another account than the one in use.", name) {
			t.Errorf("%s: %+v %s", name, r.Error, r.Data)
		}
	}
	// A tool says it in the same words, and nothing of the session in the list.
	if r := w.Tool("web", "cse_b", sessions.ToolList, sessions.ListArgs{AddressOrID: "cse_a"}); r.OK || !strings.Contains(r.Error.Message, "another account") {
		t.Errorf("the tool: %+v", r)
	}
	text := w.toolText("cse_b", sessions.ToolList)
	if !strings.HasSuffix(text, "\n\n1 session of another account is not shown.\n") || strings.Contains(text, "secret") || strings.Contains(text, "web/1") {
		t.Errorf("the tool's list:\n%s", text)
	}
	r := w.Call(coretest.Terminal(), true, sessions.OpList, sessions.ListArgs{AddressOrID: "cse_x"})
	if r.OK || strings.Contains(r.Error.Message, "account") {
		t.Errorf("one that is not there: %+v", r.Error)
	}
	// Its own identity it is always told.
	if text := w.toolText("cse_a", sessions.ToolWhoami); !strings.Contains(text, "alpha secret") {
		t.Errorf("whoami:\n%s", text)
	}
}

// ask sends a request as a terminal does; then is given the answer when it comes.
func (w *world) ask(op string, args any, then func(api.Response)) {
	w.t.Helper()
	req, err := api.NewRequest(op, "", args)
	if err != nil {
		w.t.Fatal(err)
	}
	w.W.Request(coretest.Terminal(), req, then)
}

// What the login's read brings to light is in the answer that waited for it.
func TestAListIsAnsweredWhenTheLoginWasRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.begun("cse_a", "acme", "alpha")
	w.inUse("acme")
	w.Settle()
	var waiting []func()
	w.v.login = func(answer func()) { waiting = append(waiting, answer) }
	ask := func(op string, args any) *api.Response {
		var got *api.Response
		w.ask(op, args, func(r api.Response) { got = &r })
		w.Settle()
		return got
	}
	if r := ask(sessions.OpList, sessions.ListArgs{Since: "yesterday-ish"}); r == nil || r.OK || len(waiting) != 0 {
		t.Errorf("a list that is asked wrongly has the login read: %+v", r)
	}
	if r := ask(sessions.OpHistory, history.Args{Since: "yesterday-ish"}); r == nil || r.OK || len(waiting) != 0 {
		t.Errorf("a history that is asked wrongly has the login read: %+v", r)
	}
	var list, hist *api.Response
	w.ask(sessions.OpList, sessions.ListArgs{}, func(r api.Response) { list = &r })
	w.ask(sessions.OpHistory, history.Args{}, func(r api.Response) { hist = &r })
	w.Settle()
	if list != nil || hist != nil || len(waiting) != 2 {
		t.Fatalf("%d wait; answered %v %v", len(waiting), list, hist)
	}
	w.inUse("other")
	for _, answer := range waiting {
		answer()
	}
	w.Settle()
	if list == nil || hist == nil || !strings.Contains(string(list.Data), `"of_other_accounts":1`) || strings.Contains(string(list.Data), "cse_a") {
		t.Errorf("the list %+v, the history %+v", list, hist)
	}
	// The status that the warden writes by itself waits for nothing.
	waiting = nil
	w.c.Status()
	w.Advance(time.Minute)
	if len(waiting) != 0 {
		t.Errorf("%d reads of the login that nobody asked for", len(waiting))
	}
}

func TestASessionThatIsNotShownKeepsItsFolderBusyAndThatIsKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	a := w.begun("cse_a", "acme", "alpha")
	b := w.begun("cse_b", "other", "beta")
	w.inUse("acme")
	w.Advance(20 * time.Second)
	want := func(when string, busy, unshown bool) {
		t.Helper()
		if f := w.c.Facts(); w.busy("web") != busy || f.BusyUnshown("web") != unshown || f.BusyUnshown("docs") {
			t.Errorf("%s: busy %v, by one that is not shown %v", when, w.busy("web"), f.BusyUnshown("web"))
		}
	}
	want("both idle", false, false)
	a["prompt"], b["prompt"] = "go", "go"
	w.Signal("web", "cse_a", "UserPromptSubmit", a)
	want("the account's own in a turn", true, false)
	w.inUse("other")
	w.Settle()
	want("another account in use", true, true)
	w.Signal("web", "cse_b", "UserPromptSubmit", b)
	want("both in a turn", true, true)
	w.inUse("acme")
	w.Settle()
	want("the first again, the other in a turn", true, true)
	w.Signal("web", "cse_b", "SessionEnd", b)
	want("the other ended", true, false)
}

func TestAFullServiceNamesNoSessionOfAnotherAccount(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.sessionProc(701, "cse_b", coretest.Start)
	w.begun("cse_a", "acme", "alpha")
	w.begun("cse_b", "other", "beta")
	w.inUse("acme")
	w.Advance(5 * time.Second)
	w.serviceLog("[ERROR] [bridge:work] At capacity (2/2), cannot spawn new session")
	w.Advance(5 * time.Second)
	want := func(when, text string, not ...string) {
		t.Helper()
		evs := w.EventsOf("session_open_failed")
		if len(evs) != 1 || evs[0].State != events.Open || evs[0].Text() != text {
			t.Fatalf("%s: %+v", when, evs)
		}
		all, _ := json.Marshal(evs)
		for _, n := range not {
			if strings.Contains(string(all), n) {
				t.Errorf("%s: %s is told: %s", when, n, all)
			}
		}
	}
	const full = "Service full, a new session could not open: close idle sessions"
	want("the first account", full+", such as box/web/1 (alpha).", "beta", "web/2")
	w.inUse("other")
	w.Settle()
	want("the other", full+", such as box/web/2 (beta).", "alpha", "web/1")
	w.inUse("a third")
	w.Settle()
	want("a third", full+" in the Claude app.", "alpha", "beta", "web/1", "web/2")
	w.inUse("acme")
	w.Settle()
	want("the first again", full+", such as box/web/1 (alpha).", "beta", "web/2")
}

func TestWhatEndsWithAFolderCountsTheSessionsThatAreNotShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.begun("cse_a", "acme", "alpha")
	for _, c := range []struct{ inUse, want string }{{"acme", "1 session ends (box/web/1)"}, {"other", "1 session ends (1 of another account)"}} {
		w.inUse(c.inUse)
		w.Settle()
		if lines := w.c.Impact("web", core.ImpactDisable); len(lines) != 1 || lines[0] != c.want {
			t.Errorf("%s: %q, want %q", c.inUse, lines, c.want)
		}
	}
	w.begun("cse_b", "other", "beta")
	w.begun("cse_c", "acme", "gamma")
	if lines := w.c.Impact("web", core.ImpactRemove); len(lines) != 1 ||
		lines[0] != "3 sessions end (box/web/2, 2 of another account); they stay in the Claude app, where they can be archived by hand" {
		t.Errorf("%q", lines)
	}
}

// One opened by hand is known by its transcript alone, which can say whose it is only
// after its start; the first list after a change of the account has it right.
func TestASessionOpenedByHandIsKnownWhenAnotherAccountIsInUse(t *testing.T) {
	t.Parallel()
	w := newWorldOn(t, coretest.Options{WorkerTakes: func(string) time.Duration { return time.Second }}, "2.1.350", "", nil, nil)
	w.inUse("acme")
	dir := filepath.Join(w.Layout.ConfigDir, "projects", "-srv-web")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tr := filepath.Join(dir, "local-h.jsonl")
	w.withHooks("local-h", "web") // recorded while its plugin had hooks
	if r := w.Call(coretest.HandHookOf("pid:777", "SessionStart"), false, coredecl.OpSignal, coredecl.SignalArgs{Event: "SessionStart",
		Payload: json.RawMessage(`{"transcript_path":"` + tr + `","session_id":"local-h","cwd":"/srv/web"}`)}); !r.OK {
		t.Fatal(r.Error)
	}
	if err := os.WriteFile(tr, []byte(ownerLine("local-h", "acme")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.wantOwner("before", "local-h", "")
	w.v.c.Publish(facts.SetAccount(claudecli.HashID("other")))
	w.Settle()
	w.wantOwner("at the change", "local-h", "acme")
}

func TestWhatAWorkerFindsOfASessionSettlesWhetherItIsShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.sessionProc(701, "cse_i", coretest.Start)
	p := w.begun("cse_a", "", "alpha")
	idle := w.begun("cse_i", "", "iota")
	w.inUse("other")
	w.Advance(5 * time.Second)
	w.serviceLog("[ERROR] [bridge:work] At capacity (2/2), cannot spawn new session")
	w.Advance(5 * time.Second)
	p["notification_type"] = "permission_prompt" // it waits for the user for good
	w.Signal("web", "cse_a", "Notification", p)
	if evs := w.EventsOf("session_open_failed"); w.c.Facts().BusyUnshown("web") || len(evs) != 1 || !strings.Contains(evs[0].Text(), "iota") {
		t.Fatalf("while it is not known: %+v", evs)
	}
	for local, path := range map[string]string{"local-cse_a": p["transcript_path"], "local-cse_i": idle["transcript_path"]} {
		appendLines(t, path, ownerLine(local, "acme"))
	}
	w.sweep()
	if !w.c.Facts().BusyUnshown("web") {
		t.Error("the folder is not marked")
	}
	if evs := w.EventsOf("session_open_failed"); strings.Contains(evs[0].Text(), "iota") {
		t.Errorf("the event names it: %s", evs[0].Text())
	}
}
