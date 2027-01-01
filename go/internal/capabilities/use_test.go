package capabilities

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/store"
)

func (e *env) from(folder, capability string, there bool) {
	e.T.Helper()
	core.SeeCapability(e.w.c, core.CapabilitySeen{Version: oldV, Capability: capability, Folder: folder, There: there})
	e.Settle()
}

func (e *env) result(capability string, want claudecheck.Result) {
	e.T.Helper()
	if r, _ := e.capability(oldV, capability); r != want {
		e.T.Errorf("%s is %q, want %q", capability, r, want)
	}
}

// Two lines fail in one folder: nothing is known of the version. One fails in a
// second folder too, with none taken between: it is missing, and one event says so.
func TestALineIsMissingOnlyOnceItFailedInSeveralFolders(t *testing.T) {
	t.Parallel()
	for _, before := range []bool{false, true} {
		e := newEnv(t, nil, usable(oldV))
		e.checked(oldV)
		e.use(oldV)
		want := claudecheck.Unknown
		if before { // a line was taken on this version before
			want = claudecheck.Yes
			e.from("docs", "session_line", true)
		}
		e.from("web", "session_line", false)
		e.from("web", "session_line", false)
		e.result("session_line", want)
		e.want(0)
		e.Restart() // the folder that failed is remembered
		e.use(oldV)
		e.from("web", "session_line", false)
		e.want(0)
		e.from("api", "session_line", false)
		e.result("session_line", claudecheck.No)
		e.want(1, "session_line")
		e.result("user_question", claudecheck.Unknown)
		e.from("docs", "session_line", false)
		e.from("shop", "session_line", false)
		e.want(1, "session_line")
	}
}

// A line taken between two failures starts the count again, also where it is known
// that the version takes lines.
func TestALineThatIsTakenForgetsTheFailures(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV))
	e.checked(oldV)
	e.use(oldV)
	for range 3 {
		e.from("web", "session_line", false)
		e.from("docs", "session_line", true)
		e.from("api", "session_line", false)
		e.from("api", "session_line", true)
	}
	e.result("session_line", claudecheck.Yes)
	e.want(0)
}

// While a version counts as without it, one use a day tries it; a line taken then
// makes it there again, and the status no longer lists it. The next loss of the same
// version is listed and not told again.
func TestOneUseADayTriesALineAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV))
	e.checked(oldV)
	e.use(oldV)
	try := func() bool {
		f, _ := records.Capability(e.w.c, oldV, "session_line")
		return f.Try != nil && f.Try()
	}
	if try() {
		t.Error("a try before anything failed")
	}
	e.from("web", "session_line", false)
	e.from("api", "session_line", false)
	if try() {
		t.Error("tried at once")
	}
	if f, _ := records.Capability(e.w.c, oldV, "session_line"); !f.Tried.Equal(e.w.c.Now()) {
		t.Errorf("found missing now, told as tried at %s", f.Tried)
	}
	e.Advance(linePassOver - time.Second)
	if try() {
		t.Error("tried before the day was over")
	}
	e.Advance(time.Second)
	if !try() || try() {
		t.Error("not one try once the day was over")
	}
	e.from("web", "session_line", false)
	e.Restart()
	e.use(oldV)
	if e.Advance(linePassOver - time.Second); try() {
		t.Error("the next warden tried before a day after the last try")
	}
	e.Advance(time.Second)
	if !try() {
		t.Error("no try the day after")
	}
	e.from("web", "session_line", true)
	e.result("session_line", claudecheck.Yes)
	e.want(1)
	e.from("web", "session_line", false)
	e.from("api", "session_line", false)
	e.want(1, "session_line")
}

// What a use shows of one session's files is missing for a version only where the one
// before had it; what a version had it has, but for what the program alone does not
// decide.
func TestWhatOneUseShows(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV), usable(newV))
	e.checked(oldV)
	e.checked(newV)
	e.use(oldV)
	e.see(oldV, "transcript", true)
	e.see(oldV, "transcript", false)
	e.see(oldV, "session_record", false)
	e.want(0, "session_record")
	e.see(oldV, "usage_request", true)
	e.see(oldV, "usage_request", false)
	e.want(1, "session_record", "usage_request")
	e.use(newV)
	e.want(1)
	e.see(newV, "transcript", false)
	e.see(newV, "session_record", false)
	e.want(2, "session_record", "transcript")
}

// A use costs no write: what is known already, and a folder that failed before,
// change nothing in the database.
func TestAUseWritesNothingItself(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV))
	e.checked(oldV)
	e.use(oldV)
	e.from("web", "session_line", true)
	e.from("web", "user_question", false)
	changes := func() (n int) {
		if err := e.w.c.Tx(func(tx *store.Tx) error { return tx.QueryRow(`SELECT total_changes()`).Scan(&n) }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := changes()
	for range 5 {
		e.from("web", "session_line", true)
		e.from("web", "user_question", false)
		e.from("web", "transcript", true)
	}
	if n := changes() - before; n > 2 { // the transcript's row, and what the version had
		t.Errorf("%d rows were written", n)
	}
	if d := e.rows(oldV)["user_question"].detail; d != `["web"]` {
		t.Errorf("the folder that failed: %s", d)
	}
}

// Only those that a session or its folder can fail by itself go by several folders.
func TestTheDeclaredUsesAreTold(t *testing.T) {
	var got []string
	for _, c := range claudecheck.Capabilities {
		if c.ByFolders {
			got = append(got, c.Name)
		}
	}
	if !slices.Equal(got, []string{"session_line", "session_wake", "user_question"}) {
		t.Errorf("told by several folders: %q", got)
	}
}
