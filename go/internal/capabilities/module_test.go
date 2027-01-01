package capabilities

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

const (
	oldV = "2.1.350"
	newV = "2.1.351"
)

// teller stands in for the module that owns the Claude Code versions.
type teller struct {
	c    core.Core
	list []core.ClaudeVersion
	// repaired is called once a repair was told.
	repaired func()
	// waits is the version whose text the services' launch specs wait for.
	waits string
}

func (*teller) Name() string       { return "teller" }
func (*teller) Declare(*decl.Decl) {}
func (w *teller) Start(c core.Core) error {
	w.c = c
	c.On(core.OnNotify(core.NotifyClaudeRepaired, core.Observe, func(any) { w.repaired() }))
	c.Contribute(core.SpecPart(func(_ string, d *core.SpecDraft) {
		if _, known := records.Capability(c, w.waits, "keep_environment"); w.waits == "" || !known {
			d.WaitFor("waiting_settings", "a text")
			return
		}
		d.Exe, d.Cwd = "/c/claude", "/srv"
	}))
	c.At(c.Now(), core.Act, "tell", func() { c.Notify(core.NotifyClaudeVersions, w.list) })
	return nil
}

type asked struct {
	*coretest.FakeClaude
	n *int
}

func (a asked) Short(ctx context.Context, args ...string) (claudecli.Printed, error) {
	*a.n++
	return a.FakeClaude.Short(ctx, args...)
}

type env struct {
	*coretest.Harness
	w *teller
	// commands counts what was asked of each version, broken fails them.
	commands map[string]*int
	broken   map[string]error
	// begun is called when a look at a version begins.
	begun func()
	// refused: no version can be asked at all.
	refused bool
	// slow: the commands of a version take a minute.
	slow bool
	// needs is what the settings need beside nestbox itself.
	needs []claudecheck.Need
}

func newEnv(t *testing.T, broken map[string]error, list ...core.ClaudeVersion) *env {
	t.Helper()
	e := &env{w: &teller{list: list}, commands: map[string]*int{}, broken: broken}
	before := func(l layout.Layout) {
		for _, v := range []string{oldV, newV} {
			plant(t, l, v, claudetext.KeepEnvironment+" "+claudetext.ConsentKey)
		}
	}
	e.Harness = coretest.New(t, coretest.Options{Folders: []string{}, Before: before, WorkerTakes: func(name string) time.Duration {
		if e.slow && strings.HasSuffix(name, "capabilities.commands") {
			return time.Minute
		}
		return 0
	}}, New(WithNeeds(func(*settings.Set) []claudecheck.Need { return append(claudecheck.Always(), e.needs...) }), WithClaude(func(_ core.Core, exe string) (claudecheck.Program, error) {
		v := filepath.Base(filepath.Dir(exe))
		if e.refused {
			return nil, errors.New("refused")
		}
		if e.begun != nil {
			e.begun()
		}
		if e.commands[v] == nil {
			e.commands[v] = new(int)
		}
		f := coretest.NewFakeClaude(v)
		f.SetError(e.broken[v])
		return asked{f, e.commands[v]}, nil
	})), e.w)
	return e
}

func plant(t *testing.T, l layout.Layout, v, content string) {
	t.Helper()
	exe := l.ClaudeExe(v)
	if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
}

func (e *env) tell(list ...core.ClaudeVersion) {
	e.T.Helper()
	e.w.list = list
	e.w.c.Notify(core.NotifyClaudeVersions, list)
	e.Settle()
}

func (e *env) asked(v string) int {
	if n := e.commands[v]; n != nil {
		return *n
	}
	return 0
}

type row struct {
	result, by, detail string
	at                 int64
}

func (e *env) rows(v string) map[string]row {
	e.T.Helper()
	out := map[string]row{}
	err := e.w.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT capability, result, found_by, detail, at FROM versions_capabilities WHERE kind = 'claude' AND version = ?`, v)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var r row
			if err := rows.Scan(&name, &r.result, &r.by, &r.detail, &r.at); err != nil {
				return err
			}
			out[name] = r
		}
		return rows.Err()
	})
	if err != nil {
		e.T.Fatal(err)
	}
	return out
}

func usable(v string) core.ClaudeVersion { return core.ClaudeVersion{Version: v, Usable: true} }

// A version there from before is looked at once, when the warden starts; the
// next warden, a rollback to it and a version told of again find nothing out
// again.
func TestAVersionThereFromBeforeIsLookedAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV), usable(newV))
	rows := e.rows(oldV)
	if len(rows) != len(claudecheck.OfExecutable()) || len(e.rows(newV)) != len(rows) {
		t.Fatalf("%d rows, and %d of the other", len(rows), len(e.rows(newV)))
	}
	if r := rows["permission_mode"]; r.result != "yes" || r.by != "help" || r.at != e.Clock.Now().UnixMilli() ||
		r.detail != `["acceptEdits","auto","bypassPermissions","default","dontAsk","plan"]` {
		t.Errorf("the modes: %+v", r)
	}
	if r := rows["keep_environment"]; r.result != "yes" || r.by != "text" || r.detail != "" {
		t.Errorf("a text: %+v", r)
	}
	before := e.asked(oldV)
	if before == 0 {
		t.Fatal("nothing was asked")
	}
	e.tell(usable(newV), usable(oldV))
	e.Restart()
	e.tell(usable(oldV))
	if n := e.asked(oldV); n != before {
		t.Errorf("asked %d times, and then %d", before, n)
	}
}

// What a verification found is kept as it came, and the warden does not look
// again.
func TestWhatAVerificationFoundIsKept(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	var found []claudecheck.Finding
	for _, c := range claudecheck.OfExecutable() {
		found = append(found, claudecheck.Finding{Capability: c.Name, Result: claudecheck.No, By: c.Found})
	}
	e.w.c.Notify(core.NotifyClaudeChecked, core.ClaudeChecked{Version: newV, Found: found})
	e.Settle()
	e.tell(usable(newV))
	e.Restart()
	if r := e.rows(newV)["trust_query"]; r.result != "no" || r.by != "answer" || e.asked(newV) != 0 {
		t.Errorf("%+v, asked %d times", r, e.asked(newV))
	}
}

// A warden that ended before the findings of a version were written, or that
// has a new capability to know of, finds out what is missing and no more.
func TestTheNextWardenFindsOutWhatIsMissing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV))
	whole := e.asked(oldV)
	change := func(sql string) {
		t.Helper()
		if err := e.w.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(sql); return err }); err != nil {
			t.Fatal(err)
		}
	}
	change(`UPDATE versions_capabilities SET result = 'no', found_by = 'answer' WHERE capability = 'login_state'`)
	change(`DELETE FROM versions_capabilities WHERE capability = 'trust_query'`)
	e.Restart()
	rows := e.rows(oldV)
	if rows["trust_query"].result != "yes" || rows["login_state"].result != "no" || e.asked(oldV) != whole+1 {
		t.Errorf("%+v, asked %d times and then %d", rows, whole, e.asked(oldV))
	}
	change(`DELETE FROM versions_capabilities`)
	e.Restart()
	if rows := e.rows(oldV); len(rows) != len(claudecheck.OfExecutable()) {
		t.Errorf("%d rows", len(rows))
	}
}

// Where no answer came the row says unknown and by nothing. The same warden does
// not look again; the next one does.
func TestAVersionThatGaveNoAnswerIsAskedByTheNextWarden(t *testing.T) {
	t.Parallel()
	broken := map[string]error{oldV: claudecli.ErrNoAnswer}
	e := newEnv(t, broken, usable(oldV))
	rows, n := e.rows(oldV), e.asked(oldV)
	if r := rows["start_options"]; r != (row{result: "unknown"}) {
		t.Errorf("%+v", r)
	}
	if r := rows["model_window"]; r.result != "yes" {
		t.Errorf("found by the version: %+v", r)
	}
	e.tell(usable(oldV))
	if e.asked(oldV) != n {
		t.Error("the same warden asked again")
	}
	delete(broken, oldV)
	e.Restart()
	if r := e.rows(oldV)["start_options"]; r.result != "yes" || r.by != "help" {
		t.Errorf("%+v", r)
	}
}

func TestTheRowsOfAVersionThatIsGoneGo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV), usable(newV))
	e.tell(usable(newV))
	if len(e.rows(oldV)) != 0 || len(e.rows(newV)) == 0 {
		t.Errorf("%d rows of the one gone, %d of the other", len(e.rows(oldV)), len(e.rows(newV)))
	}
	e.w.list = nil
	e.Restart()
	if len(e.rows(newV)) != 0 {
		t.Error("rows of a version gone while no warden ran")
	}
}

// A version that no service may run is not run to look at it, and keeps what is
// known of it.
func TestAVersionThatCannotBeUsedIsNotAsked(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, core.ClaudeVersion{Version: oldV}, usable(newV))
	if e.asked(oldV) != 0 || len(e.rows(oldV)) != 0 {
		t.Errorf("asked %d times, %d rows", e.asked(oldV), len(e.rows(oldV)))
	}
	e.tell(core.ClaudeVersion{Version: newV})
	if len(e.rows(newV)) == 0 {
		t.Error("what was known of it is gone")
	}
}

// A verification that comes while a look at the version is under way stands.
func TestAVerificationDuringALookStands(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.begun = func() {
		e.w.c.Notify(core.NotifyClaudeChecked, core.ClaudeChecked{Version: newV,
			Found: []claudecheck.Finding{{Capability: "login_state", Result: claudecheck.No, By: decl.FoundByAnswer}}})
	}
	e.tell(usable(newV))
	if rows := e.rows(newV); rows["login_state"].result != "no" || rows["start_options"].result != "yes" {
		t.Errorf("%+v", rows)
	}
}

func TestAVersionThatGoesDuringALookLeavesNoRows(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.begun = func() { e.w.c.Notify(core.NotifyClaudeVersions, []core.ClaudeVersion(nil)) }
	e.tell(usable(newV))
	if rows := e.rows(newV); len(rows) != 0 {
		t.Errorf("%+v", rows)
	}
}

// After a repair the version is looked at again, and a look at the damaged one
// that ends later does not count.
func TestARepairedVersionIsLookedAtAgain(t *testing.T) {
	t.Parallel()
	for _, during := range []bool{false, true} {
		e := newEnv(t, nil)
		whole := func() { plant(t, e.Layout, newV, claudetext.KeepEnvironment+" "+claudetext.ConsentKey) }
		plant(t, e.Layout, newV, "damaged")
		e.w.repaired = whole
		if during {
			e.begun = func() {
				e.begun = nil
				e.w.c.Notify(core.NotifyClaudeRepaired, newV)
			}
		}
		e.tell(usable(newV))
		if !during {
			if r := e.rows(newV)["keep_environment"]; r.result != "no" {
				t.Fatalf("the damaged one: %+v", r)
			}
			e.w.c.Notify(core.NotifyClaudeRepaired, newV)
			e.Settle()
		}
		if r := e.rows(newV)["keep_environment"]; r.result != "yes" {
			t.Errorf("repaired during the look (%v): %+v", during, r)
		}
	}
}

// What could not be written is found out by the next warden.
func TestAWriteThatFailsLosesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	do := func(sql string) {
		t.Helper()
		if err := e.w.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(sql); return err }); err != nil {
			t.Fatal(err)
		}
	}
	do(`ALTER TABLE versions_capabilities RENAME TO aside`)
	e.tell(usable(newV))
	do(`ALTER TABLE aside RENAME TO versions_capabilities`)
	if len(e.rows(newV)) != 0 {
		t.Fatal("rows without a table")
	}
	e.Restart()
	if n := len(e.rows(newV)); n != len(claudecheck.OfExecutable()) {
		t.Errorf("%d rows", n)
	}
}

func (e *env) capability(v, name string) (claudecheck.Result, bool) {
	f, known := records.Capability(e.w.c, v, name)
	return f.Result, known
}

// The other modules get what was found of a version, whatever else is there, and
// "not known yet" while it is being found out.
func TestTheOtherModulesAreToldWhatAVersionCanDo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	plant(t, e.Layout, oldV, claudetext.ConsentKey)
	during := true
	e.begun = func() {
		_, during = e.capability(newV, "keep_environment")
		e.begun = nil
	}
	e.tell(usable(oldV), usable(newV))
	if during {
		t.Error("known while it was being found out")
	}
	for v, want := range map[string]claudecheck.Result{oldV: claudecheck.No, newV: claudecheck.Yes} {
		if got, known := e.capability(v, "keep_environment"); got != want || !known {
			t.Errorf("%s: %q, known %v", v, got, known)
		}
	}
	if f, known := records.Capability(e.w.c, newV, "permission_mode"); !known || len(f.Detail) != 6 {
		t.Errorf("the modes: %+v", f)
	}
	if got, known := e.capability("", "keep_environment"); got != claudecheck.Unknown || !known {
		t.Errorf("no version: %q, known %v", got, known)
	}
	before := e.asked(newV)
	e.Restart()
	if got, known := e.capability(newV, "keep_environment"); got != claudecheck.Yes || !known || e.asked(newV) != before {
		t.Errorf("after a restart: %q, known %v", got, known)
	}
}

// A service's launch spec can wait for a text of the program file, so the search
// waits for no command of any version, and a spec that waited is built at once.
func TestTheTextsWaitForNoCommand(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.slow = true
	plant(t, e.Layout, newV, "damaged")
	e.w.repaired = func() { plant(t, e.Layout, newV, claudetext.KeepEnvironment) }
	e.w.waits = newV
	e.tell(usable(oldV), usable(newV))
	if _, known := e.capability(oldV, "start_options"); known {
		t.Fatal("the commands of the first version are over")
	}
	e.w.c.Notify(core.NotifyClaudeRepaired, newV)
	e.Settle()
	if got, known := e.capability(newV, "keep_environment"); got != claudecheck.Yes || !known {
		t.Errorf("the repaired one: %q, known %v", got, known)
	}
	if specs, _, _ := e.Keeper.State(); specs[ipc.Folder(core.EntryFolder)].Exe == "" {
		t.Errorf("the spec that waited was not built: %+v", specs)
	}
}

// A text missing from a damaged program file is looked for again by the next
// warden, whoever put the file right.
func TestATextThatWasMissingIsLookedForAgainByTheNextWarden(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	plant(t, e.Layout, newV, "cut off")
	e.tell(usable(newV))
	if got, _ := e.capability(newV, "keep_environment"); got != claudecheck.No {
		t.Fatalf("the damaged one: %q", got)
	}
	plant(t, e.Layout, newV, claudetext.KeepEnvironment)
	e.w.list = []core.ClaudeVersion{usable(newV)}
	e.Restart()
	if got, _ := e.capability(newV, "keep_environment"); got != claudecheck.Yes {
		t.Errorf("put right: %q", got)
	}
}

// A look that ends without an answer ends the wait too: what cannot be told
// counts as there, and holds no service.
func TestNothingWaitsForALookThatFailed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	if err := os.Remove(e.Layout.ClaudeExe(newV)); err != nil {
		t.Fatal(err)
	}
	e.tell(usable(newV))
	if got, known := e.capability(newV, "keep_environment"); got != claudecheck.Unknown || !known {
		t.Errorf("no program file: %q, known %v", got, known)
	}
	e.refused = true
	if _, known := e.capability(oldV, "keep_environment"); known {
		t.Error("known without a look")
	}
	e.Settle()
	for _, name := range []string{"keep_environment", "start_options"} {
		if got, known := e.capability(oldV, name); got != claudecheck.Unknown || !known {
			t.Errorf("%s of a version that cannot be asked: %q, known %v", name, got, known)
		}
	}
}

// A version that nobody told of is looked at when it is asked for, and one that
// gave no answer again after a while.
func TestAVersionIsLookedAtWhenItIsAskedFor(t *testing.T) {
	t.Parallel()
	broken := map[string]error{newV: claudecli.ErrNoAnswer}
	e := newEnv(t, broken)
	if _, known := e.capability(newV, "start_options"); known {
		t.Fatal("known without a look")
	}
	e.Settle()
	delete(broken, newV)
	n := e.asked(newV)
	e.Advance(lookAgain - time.Second)
	if got, known := e.capability(newV, "start_options"); got != claudecheck.Unknown || !known {
		t.Errorf("without an answer: %q, known %v", got, known)
	}
	e.Settle()
	if e.asked(newV) != n {
		t.Error("asked again at once")
	}
	e.Advance(time.Second)
	e.capability(newV, "start_options")
	e.Settle()
	if got, _ := e.capability(newV, "start_options"); got != claudecheck.Yes {
		t.Errorf("asked again: %q", got)
	}
	e.tell()
	if _, known := e.capability(newV, "start_options"); known {
		t.Error("a version that is gone is still known")
	}
}

func (e *env) lost() []string {
	var out []string
	for _, ev := range e.EventsOf("claude_capability_lost") {
		out = append(out, ev.What)
	}
	return out
}

func option(name, folder string) claudecheck.Need {
	return claudecheck.Need{Capability: "start_options", Item: name, Key: "folder.service.extra_flags", Folder: folder}
}

// A new version that lacks what the settings need is told of once for each thing,
// whatever needs it, by a later check and the next warden no more.
func TestWhatANewVersionLacksIsToldOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV))
	plant(t, e.Layout, newV, claudetext.ConsentKey)
	e.needs = []claudecheck.Need{option("--gone", "a"), option("--gone", "b"), option("--name", "a"), {Capability: "keep_environment", Key: "entry.create_session"}}
	checked := core.ClaudeChecked{Version: newV, Found: []claudecheck.Finding{
		{Capability: "login_state", Result: claudecheck.Yes, By: decl.FoundByAnswer},
		{Capability: "start_options", Result: claudecheck.Yes, By: decl.FoundByHelp, Detail: append([]string{"--other"}, claudecheck.ServiceOptions...)},
		{Capability: "keep_environment", Result: claudecheck.No, By: decl.FoundByText}}}
	want := []string{"Claude Code " + newV + " is not used: it lacks the start option --gone, which folder.service.extra_flags of a (and 1 more) needs.",
		"Claude Code " + newV + " is not used: it lacks the start option --keep-environment, which entry.create_session needs."}
	for range 2 {
		e.w.c.Notify(core.NotifyClaudeChecked, checked)
		e.Settle()
		if got := e.lost(); !slices.Equal(sorted(got), sorted(want)) {
			t.Fatalf("told %q", got)
		}
		e.w.list = []core.ClaudeVersion{usable(oldV), usable(newV)}
		e.Restart()
	}
	e.w.c.Publish(facts.SetClaudeInUse(newV)) // which is another matter, told once too
	e.Settle()
	e.w.c.Notify(core.NotifySettings, nil)
	e.Settle()
	if got := e.lost(); len(got) != 4 || !slices.ContainsFunc(got, func(s string) bool {
		return strings.HasSuffix(s, "which entry.create_session needs, so the service starts with a session of its own.")
	}) {
		t.Errorf("in use: told %q", got)
	}
}

func sorted(s []string) []string { return slices.Sorted(slices.Values(s)) }

// The version in use stays in use and is told of too: at the look at it, when it
// comes into use and when a setting typed into a file needs more of it.
func TestWhatTheVersionInUseLacksIsTold(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.tell(usable(oldV), usable(newV))
	if got := e.lost(); len(got) != 0 {
		t.Fatalf("told %q with nothing lacking", got)
	}
	e.needs = []claudecheck.Need{option("--gone", "a")}
	e.w.c.Publish(facts.SetClaudeInUse(newV))
	e.Settle()
	const first = "Claude Code " + newV + " stays in use, though it lacks the start option --gone, which folder.service.extra_flags of a needs, so " +
		"a service that does not start with it starts without it."
	if got := e.lost(); !slices.Equal(got, []string{first}) {
		t.Fatalf("told %q", got)
	}
	e.needs = append(e.needs, option("--more", "a"))
	for range 2 {
		e.w.c.Notify(core.NotifySettings, nil)
		e.Settle()
	}
	if got := e.lost(); len(got) != 2 {
		t.Errorf("told %q", got)
	}
}

// Where the version in use is below the lowest that nestbox runs, the event says
// which setting to change so that the services start; nestbox's own need is none.
func TestTheEventNamesTheSettingThatKeepsTheServicesOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.w.c.Publish(facts.SetClaudeInUse("2.1.330"))
	e.needs = []claudecheck.Need{option("--gone", "a")}
	e.w.c.Notify(core.NotifyClaudeChecked, core.ClaudeChecked{Version: newV, Found: []claudecheck.Finding{
		{Capability: "login_state", Result: claudecheck.No, By: decl.FoundByAnswer},
		{Capability: "start_options", Result: claudecheck.Yes, By: decl.FoundByHelp, Detail: claudecheck.ServiceOptions}}})
	e.Settle()
	var got []string
	for _, ev := range e.EventsOf("claude_capability_lost") {
		got = append(got, ev.What+"|"+ev.ToDo)
	}
	want := []string{
		"Claude Code " + newV + " is not used: it lacks an answer that says whether anyone is logged in, which nestbox needs.|",
		"Claude Code " + newV + " is not used: it lacks the start option --gone, which folder.service.extra_flags of a needs; 2.1.330 is below the minimum, so no service starts.|" +
			"Change folder.service.extra_flags of a so that the services can start."}
	if !slices.Equal(sorted(got), sorted(want)) {
		t.Errorf("told %q", got)
	}
}
