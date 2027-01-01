package events_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

var ctx = context.Background()

var t0 = time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)

// Codes of the tests, standing for those the modules declare.
var (
	codeDown      = events.Define("folder_down", events.Action, events.Doc("A folder is down."))
	codeRecovered = events.Define("folder_recovered", events.Record, events.Doc("A folder is back online."))
	codeRefused   = events.Define("change_refused", events.Record, events.Doc("A change was refused."), events.Shared())
	codeLogin     = events.Define("login_expiring", events.Action, events.Doc("The login expires soon."))
	testCodes     = []decl.Code{codeDown, codeRecovered, codeRefused, codeLogin}
)

type env struct {
	lay  layout.Layout
	clk  *clocktest.Fake
	sink *logtest.Sink
	db   *store.DB
	s    *events.Store
	// extra are codes the store knows beside testCodes.
	extra []decl.Code
}

func newEnv(t *testing.T) *env { t.Helper(); return newEnvWith(t) }

// newEnvWith is newEnv whose store also knows the codes given.
func newEnvWith(t *testing.T, extra ...decl.Code) *env {
	t.Helper()
	dir := t.TempDir()
	lay, err := layout.New(layout.Linux, dir, func(k string) string {
		if k == "XDG_DATA_HOME" {
			return filepath.Join(dir, "share")
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{lay: lay, clk: clocktest.New(t0), sink: &logtest.Sink{}}
	e.db, err = store.Open(lay, store.Options{Reader: 2, Version: "1.0.0", Clock: e.clk})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.db.Close() })
	d := decl.New(events.Module)
	events.Declare(d)
	if err := e.db.Migrate(store.Module{Name: d.Module(), Migrations: d.Migrations()}); err != nil {
		t.Fatal(err)
	}
	e.extra = extra
	e.s = e.newStore(t, "mini")
	return e
}

func (e *env) newStore(t *testing.T, host string) *events.Store {
	t.Helper()
	s, err := events.New(e.db, events.Options{Host: host, Codes: append(slices.Clone(testCodes), e.extra...), Clock: e.clk,
		Log: logx.New(e.sink, e.clk, nil, "warden")})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (e *env) emit(t *testing.T, c *events.Code, o events.Occurrence) int64 {
	t.Helper()
	id, err := e.s.Emit(ctx, c, o)
	if err != nil {
		t.Fatalf("emit %s: %v", c.Name(), err)
	}
	return id
}

func (e *env) list(t *testing.T, all bool) []events.Event {
	t.Helper()
	evs, err := e.s.List(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func (e *env) open(t *testing.T) []events.Event {
	t.Helper()
	evs, err := e.s.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func ids(evs []events.Event) []int64 {
	var out []int64
	for _, ev := range evs {
		out = append(out, ev.ID)
	}
	return out
}

func find(t *testing.T, evs []events.Event, id int64) events.Event {
	t.Helper()
	for _, ev := range evs {
		if ev.ID == id {
			return ev
		}
	}
	t.Fatalf("event %d not in %v", id, ids(evs))
	return events.Event{}
}

func TestAnEventStatesHostFolderWhatHappenedAndWhatToDo(t *testing.T) {
	e := newEnv(t)
	id := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "The service of web has been offline for 15 minutes.",
		ToDo: "Run nestbox restart web, or look at nestbox logs web.", Fields: map[string]string{"since": "07:45"}})
	ev := find(t, e.list(t, false), id)
	if ev.Code != "folder_down" || ev.Kind != decl.ActionEvent || !ev.Known || ev.Host != "mini" ||
		ev.Folder != "web" || ev.State != events.Open || !ev.Started.Equal(t0) || ev.Fields["since"] != "07:45" {
		t.Errorf("stored event: %+v", ev)
	}
	if !ev.NeedsUser() {
		t.Error("an action event must say the user has to act")
	}
	line := ev.Line()
	for _, part := range []string{"mini", "web", "has been offline", "for 15 minutes: run nestbox restart web", "needs you"} {
		if !strings.Contains(line, part) {
			t.Errorf("line %q lacks %q", line, part)
		}
	}
	recID := e.emit(t, codeRecovered, events.Occurrence{Folder: "web", What: "web is online again."})
	rec := find(t, e.list(t, true), recID)
	if rec.NeedsUser() || strings.Contains(rec.Line(), "needs you") || !strings.Contains(rec.Line(), "recorded") {
		t.Errorf("a record needs no action: %q", rec.Line())
	}
}

func TestAnEventNeedsTheUserOnlyWhileItIsOpen(t *testing.T) {
	e := newEnv(t)
	resolved := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "The service of web is offline."})
	acked := e.emit(t, codeLogin, events.Occurrence{What: "The login expires in 7 days.", ToDo: "Renew it."})
	for _, id := range []int64{resolved, acked} {
		if ev := find(t, e.list(t, true), id); !ev.NeedsUser() {
			t.Errorf("an open action event does not need the user: %+v", ev)
		}
	}
	if n, err := e.s.Resolve(ctx, codeDown, "web", ""); err != nil || n != 1 {
		t.Fatalf("resolved %d, %v", n, err)
	}
	if err := e.s.Ack(ctx, acked, "terminal"); err != nil {
		t.Fatal(err)
	}
	for id, state := range map[int64]events.State{resolved: events.Closed, acked: events.Acknowledged} {
		if ev := find(t, e.list(t, true), id); ev.State != state || ev.NeedsUser() {
			t.Errorf("a closed event is %q, needs the user: %v", ev.State, ev.NeedsUser())
		}
	}
}

func TestARepeatedOccurrenceUpdatesTheOpenEventInsteadOfOpeningAnother(t *testing.T) {
	e := newEnv(t)
	first := e.emit(t, codeLogin, events.Occurrence{What: "The login expires in 7 days.", ToDo: "Renew it."})
	e.clk.Advance(96 * time.Hour)
	second := e.emit(t, codeLogin, events.Occurrence{What: "The login expires in 3 days.", ToDo: "Renew it."})
	if second != first {
		t.Fatalf("a second occurrence opened event %d beside %d", second, first)
	}
	open := e.open(t)
	if len(open) != 1 {
		t.Fatalf("open events: %v", ids(open))
	}
	if open[0].What != "The login expires in 3 days." || !open[0].Updated.Equal(t0.Add(96*time.Hour)) ||
		!open[0].Started.Equal(t0) {
		t.Errorf("the open event was not updated: %+v", open[0])
	}
	// Another folder or content key is another matter.
	a := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	b := e.emit(t, codeDown, events.Occurrence{Folder: "api", What: "api is down."})
	c := e.emit(t, codeDown, events.Occurrence{Folder: "api", Key: "second-cause", What: "api is down again."})
	if a == b || b == c {
		t.Errorf("distinct matters share an event: %d %d %d", a, b, c)
	}
	if got := len(e.open(t)); got != 4 {
		t.Errorf("open events: %d, want 4", got)
	}
}

func TestOpenEventsAreListedAtOnceOldestFirst(t *testing.T) {
	e := newEnv(t)
	var want []int64
	for _, f := range []string{"a", "b", "c"} {
		want = append(want, e.emit(t, codeDown, events.Occurrence{Folder: f, What: f + " is down."}))
		e.clk.Advance(time.Minute)
	}
	e.emit(t, codeRefused, events.Occurrence{What: "A change from a folder was refused."})
	if got := ids(e.open(t)); !slices.Equal(got, want) {
		t.Errorf("open events %v, want %v", got, want)
	}
}

func TestAnEventClosesWhenItsCauseClearsAndTheSameMatterThenOpensAgain(t *testing.T) {
	e := newEnv(t)
	id := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	e.clk.Advance(time.Hour)
	n, err := e.s.Resolve(ctx, codeDown, "web", "")
	if err != nil || n != 1 {
		t.Fatalf("resolve: %d, %v", n, err)
	}
	if len(e.open(t)) != 0 {
		t.Fatal("the event is still open")
	}
	ev := find(t, e.list(t, true), id)
	if ev.State != events.Closed || !ev.Ended.Equal(t0.Add(time.Hour)) || ev.MarkedBy != "" {
		t.Errorf("closed event: %+v", ev)
	}
	// Nothing open is not an error.
	if n, err := e.s.Resolve(ctx, codeDown, "web", ""); err != nil || n != 0 {
		t.Errorf("second resolve: %d, %v", n, err)
	}
	// A later occurrence is a new event.
	if again := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."}); again == id {
		t.Error("an occurrence after closing reused the closed event")
	}
}

func TestResolvingByContentKeyClosesOnlyThatMatter(t *testing.T) {
	e := newEnv(t)
	a := e.emit(t, codeDown, events.Occurrence{Folder: "web", Key: "one", What: "first cause"})
	b := e.emit(t, codeDown, events.Occurrence{Folder: "web", Key: "two", What: "second cause"})
	if n, err := e.s.Resolve(ctx, codeDown, "web", "one"); err != nil || n != 1 {
		t.Fatalf("resolve one: %d, %v", n, err)
	}
	if got := ids(e.open(t)); !slices.Equal(got, []int64{b}) {
		t.Errorf("open after closing %d: %v", a, got)
	}
	c := e.emit(t, codeDown, events.Occurrence{Folder: "web", Key: "three", What: "third cause"})
	if n, err := e.s.ResolveAll(ctx, codeDown, "web"); err != nil || n != 2 {
		t.Errorf("resolve all of web: %d, %v (open were %d and %d)", n, err, b, c)
	}
	if len(e.open(t)) != 0 {
		t.Error("events of web are still open")
	}
}

func TestEveryOpenEventOfAFolderClosesWhateverItsCodeAndOtherFoldersStay(t *testing.T) {
	e := newEnv(t)
	e.emit(t, codeDown, events.Occurrence{Folder: "web", Key: "one", What: "web is down."})
	held := e.emit(t, codeLogin, events.Occurrence{Folder: "web", What: "The login expires soon."})
	if err := e.s.Ack(ctx, held, "terminal"); err != nil {
		t.Fatal(err)
	}
	other := e.emit(t, codeDown, events.Occurrence{Folder: "docs", What: "docs is down."})
	host := e.emit(t, codeLogin, events.Occurrence{What: "The login expires soon."})
	if n, err := e.s.ResolveFolder(ctx, "web"); err != nil || n != 2 {
		t.Fatalf("resolve web: %d, %v", n, err)
	}
	if got := ids(e.open(t)); !slices.Equal(got, []int64{host, other}) && !slices.Equal(got, []int64{other, host}) {
		t.Errorf("open: %v, want only docs's and the host's", got)
	}
	// The acknowledged one's hold ended: a new occurrence opens again.
	if again := e.emit(t, codeLogin, events.Occurrence{Folder: "web", What: "The login expires soon."}); again == held {
		t.Error("an occurrence after closing reused the acknowledged event")
	}
	if n, err := e.s.ResolveFolder(ctx, ""); err == nil || n != 0 {
		t.Errorf("an empty folder closed %d events, %v; want an error", n, err)
	}
}

func TestAcknowledgingAnEventClosesItAndRecordsWhoMarkedIt(t *testing.T) {
	e := newEnv(t)
	id := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	if err := e.s.Ack(ctx, id, ""); err == nil {
		t.Error("an acknowledgement without who marked it was accepted")
	}
	e.clk.Advance(time.Minute)
	if err := e.s.Ack(ctx, id, "mini/entry/3"); err != nil {
		t.Fatal(err)
	}
	ev := find(t, e.list(t, true), id)
	if ev.State != events.Acknowledged || ev.MarkedBy != "mini/entry/3" || !ev.Ended.Equal(t0.Add(time.Minute)) {
		t.Errorf("acknowledged event: %+v", ev)
	}
	if err := e.s.Ack(ctx, id, "terminal"); !errors.Is(err, events.ErrNotOpen) {
		t.Errorf("acknowledging a closed event: %v, want ErrNotOpen", err)
	}
	if err := e.s.Ack(ctx, 999, "terminal"); !errors.Is(err, events.ErrNotOpen) {
		t.Errorf("acknowledging no event: %v, want ErrNotOpen", err)
	}
	// The cause clearing ends the matter the acknowledgement left; the event
	// stays acknowledged.
	if n, err := e.s.Resolve(ctx, codeDown, "web", ""); err != nil || n != 1 {
		t.Errorf("resolve after ack: %d, %v", n, err)
	}
	if ev := find(t, e.list(t, true), id); ev.State != events.Acknowledged || ev.MarkedBy != "mini/entry/3" {
		t.Errorf("after the cause cleared: %+v", ev)
	}
	if n, err := e.s.Resolve(ctx, codeDown, "web", ""); err != nil || n != 0 {
		t.Errorf("second resolve after ack: %d, %v", n, err)
	}
}

func TestAnAcknowledgedMatterOpensNoRepeatedEventUntilItsCauseClears(t *testing.T) {
	e := newEnv(t)
	out := &output{}
	e.s.AddOutput(out)
	id := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	e.clk.Advance(time.Minute)
	if err := e.s.Ack(ctx, id, "terminal"); err != nil {
		t.Fatal(err)
	}
	before := find(t, e.list(t, true), id)
	records := len(e.sink.Records())
	// The judge keeps seeing the folder down.
	e.clk.Advance(time.Minute)
	if again := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is still down."}); again != id {
		t.Errorf("an occurrence of the acknowledged matter gave %d, want %d", again, id)
	}
	if open := e.open(t); len(open) != 0 {
		t.Errorf("the acknowledged matter opened again: %+v", open)
	}
	if after := find(t, e.list(t, true), id); !reflect.DeepEqual(after, before) {
		t.Errorf("the acknowledged event changed\n got %+v\nwant %+v", after, before)
	}
	if len(e.list(t, true)) != 1 || len(out.got) != 1 || len(e.sink.Records()) != records {
		t.Errorf("events %d, delivered %d, records %d after %d", len(e.list(t, true)), len(out.got),
			len(e.sink.Records()), records)
	}
	// Another folder's matter is not held by it.
	if other := e.emit(t, codeDown, events.Occurrence{Folder: "api", What: "api is down."}); other == id {
		t.Error("another folder's matter was held by the acknowledgement")
	}
	// Once the cause clears, the same matter opens a new event.
	if _, err := e.s.Resolve(ctx, codeDown, "web", ""); err != nil {
		t.Fatal(err)
	}
	again := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down again."})
	if again == id || find(t, e.open(t), again).What != "web is down again." {
		t.Errorf("after the cause cleared: %d (acknowledged %d)", again, id)
	}
}

// migrated makes the tables as they were after the migration at, lets put write
// rows there, runs the later migrations and gives the rows as id|code|kind|
// state|held|opening handed out|end handed out, with the time of the end.
func migrated(t *testing.T, at int, put func(db *sql.DB)) []string {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := decl.New(events.Module)
	events.Declare(d)
	for _, m := range d.Migrations() {
		if m.Version == at+1 {
			put(db)
		}
		if _, err := db.Exec(m.SQL); err != nil {
			t.Fatalf("migration %d: %v", m.Version, err)
		}
	}
	rows, err := db.Query(`SELECT id || '|' || code || '|' || kind || '|' || state || '|' || held || '|' || opening_handed_out || '|' ||
		end_handed_out || '|' || ended_at FROM events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if _, err := db.Exec(`SELECT shown FROM events`); err == nil {
		t.Error("the column nothing reads is still there")
	}
	return out
}

// putEvent writes an event as an earlier build stored it.
func putEvent(t *testing.T, db *sql.DB, code, kind, key, state string, held int, ended int64) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO events (code, kind, host, folder, what, state, dedupe_key, content_key, started_at, updated_at,
		held, ended_at, shown) VALUES (?, ?, 'mini', '', 'text', ?, ?, ?, 5, 5, ?, ?, 1)`,
		code, kind, state, code+"|"+key, key, held, ended); err != nil {
		t.Fatal(err)
	}
}

func TestAMigratedInformationEventBecomesARecordThatNeverOpens(t *testing.T) {
	got := migrated(t, 1, func(db *sql.DB) {
		putEvent(t, db, "folder_recovered", "info", "web", "open", 0, 0)
		putEvent(t, db, "folder_recovered", "info", "api", "resolved", 0, 7)
	})
	if want := []string{"1|folder_recovered|record|record|0|1|1|5", "2|folder_recovered|record|record|0|1|1|7"}; !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestStoredEventsOfTheTwoChangedKindsBecomeRecordsThatNeverOpen(t *testing.T) {
	// As an earlier build stored them: refusals and changes of a restored service
	// settings file, open and held, and a direct edit held pending, which keeps
	// its kind.
	got := migrated(t, 2, func(db *sql.DB) {
		putEvent(t, db, "nestbox_update_refused", "action", "1.1.0", "open", 0, 0)
		putEvent(t, db, "nestbox_update_refused", "action", "1.2.0", "resolved", 1, 0)
		putEvent(t, db, "unconfirmed_change_detected", "action", "service_settings:alpha", "open", 0, 0)
		putEvent(t, db, "unconfirmed_change_detected", "action", "service_settings:beta", "resolved", 1, 0)
		putEvent(t, db, "unconfirmed_change_detected", "action", "direct_edit:settings.toml", "open", 0, 0)
	})
	want := []string{"1|nestbox_update_refused|record|record|0|1|1|5", "2|nestbox_update_refused|record|record|0|1|1|5",
		"3|service_settings_restored|record|record|0|1|1|5", "4|service_settings_restored|record|record|0|1|1|5",
		"5|unconfirmed_change_detected|action|open|0|1|0|0"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// Every event keeps the state it had, in the word that is shown, and none is
// left to be handed out but the end of one that has not ended.
func TestTheStatesAnEarlierVersionStoredBecomeTheWordsThatAreShown(t *testing.T) {
	got := migrated(t, 3, func(db *sql.DB) {
		putEvent(t, db, "disk_low", "action", "a", "open", 0, 0)
		putEvent(t, db, "disk_low", "action", "b", "resolved", 0, 7)
		putEvent(t, db, "disk_low", "action", "c", "acknowledged", 0, 7)
		putEvent(t, db, "disk_low", "action", "d", "acknowledged", 1, 7)
		putEvent(t, db, "change_refused", "record", "e", "resolved", 0, 5)
	})
	want := []string{"1|disk_low|action|open|0|1|0|0", "2|disk_low|action|closed|0|1|1|7", "3|disk_low|action|acknowledged|0|1|1|7",
		"4|disk_low|action|acknowledged|1|1|0|7", "5|change_refused|record|record|0|1|1|5"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// marks are the stored marks of an event: its opening and its end handed out.
func (e *env) marks(t *testing.T, id int64) (out string) {
	t.Helper()
	if err := e.db.Tx(ctx, func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT opening_handed_out || ' ' || end_handed_out FROM events WHERE id = ?`, id).Scan(&out)
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// given hands out all that is due, which want names.
func (e *env) given(t *testing.T, want ...string) (due []events.Due) {
	t.Helper()
	if err := e.db.Tx(ctx, func(tx *store.Tx) (err error) {
		if due, err = e.s.Due(ctx, tx); err != nil {
			return err
		}
		return e.s.HandedOut(ctx, tx, due)
	}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range due {
		s := d.Code + " " + d.Folder
		if d.Opening {
			s += " opening"
		}
		if d.End {
			s += " end"
		}
		got = append(got, s)
	}
	if !slices.Equal(got, want) {
		t.Errorf("due %q, want %q", got, want)
	}
	return due
}

// It is told once that something is due: at an opening and at an end, and not at an occurrence
// more, an acknowledgement or a record.
func TestItIsSaidThatSomethingIsDueOnlyWhereItIs(t *testing.T) {
	e := newEnv(t)
	said := 0
	s, err := events.New(e.db, events.Options{Host: "mini", Codes: testCodes, Clock: e.clk, Changed: func() { said++ }})
	if err != nil {
		t.Fatal(err)
	}
	is := func(want int, when string) {
		t.Helper()
		if said != want {
			t.Errorf("%s: said %d times, want %d", when, said, want)
		}
	}
	id, err := s.Emit(ctx, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	if err != nil {
		t.Fatal(err)
	}
	is(1, "opened")
	_, err = s.Emit(ctx, codeDown, events.Occurrence{Folder: "web", What: "web is still down."})
	is(1, "once more")
	err = errors.Join(err, s.Ack(ctx, id, "terminal"))
	_, err2 := s.Emit(ctx, codeRefused, events.Occurrence{What: "refused"})
	is(1, "acknowledged, and a record")
	_, err3 := s.Resolve(ctx, codeDown, "web", "")
	is(2, "its cause cleared")
	_, err4 := s.Resolve(ctx, codeDown, "web", "")
	is(2, "nothing to clear")
	_, err5 := s.Emit(ctx, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	_, err6 := e.newStore(t, "studio").Emit(ctx, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	err = errors.Join(err, err5, err6, s.SetHost(ctx, "studio"))
	is(4, "ended by a rename of the host")
	if err := errors.Join(err, err2, err3, err4); err != nil {
		t.Fatal(err)
	}
}

// What is due is found without going through the events that are kept.
func TestWhatIsDueIsFoundByItsIndex(t *testing.T) {
	e := newEnv(t)
	var id, parent, unused int
	var plan string
	if err := e.db.Tx(ctx, func(tx *store.Tx) error {
		return tx.QueryRow(`EXPLAIN QUERY PLAN SELECT id FROM events WHERE opening_handed_out = 0 OR end_handed_out = 0 AND state != 'open' AND held = 0`).Scan(&id, &parent, &unused, &plan)
	}); err != nil || !strings.Contains(plan, "events_due") {
		t.Errorf("%s, %v", plan, err)
	}
}

func TestAnEventIsDueOnceWhenItOpensAndWhenItsCauseClears(t *testing.T) {
	e := newEnv(t)
	is := func(id int64, want, when string) {
		t.Helper()
		if got := e.marks(t, id); got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	down := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	is(down, "0 0", "opened")
	e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is still down."})
	is(down, "0 0", "updated")
	if _, err := e.s.Resolve(ctx, codeDown, "web", ""); err != nil {
		t.Fatal(err)
	}
	is(down, "0 0", "closed")
	e.given(t, "folder_down web opening end")
	is(down, "1 1", "closed, once it was handed out")

	acked := e.emit(t, codeDown, events.Occurrence{Folder: "api", What: "api is down."})
	if err := e.s.Ack(ctx, acked, "terminal"); err != nil {
		t.Fatal(err)
	}
	e.given(t, "folder_down api opening")
	is(acked, "1 0", "acknowledged while its cause lasts")
	if _, err := e.s.Resolve(ctx, codeDown, "api", ""); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(time.Hour)
	if due := e.given(t, "folder_down api end"); !due[0].Ended.Equal(e.clk.Now()) {
		t.Errorf("it ended at %s, and was acknowledged before", due[0].Ended)
	}
	is(acked, "1 1", "acknowledged, its cause cleared")
	is(e.emit(t, codeRefused, events.Occurrence{What: "refused"}), "1 1", "a record")
	e.given(t)
}

// A matter that has an event under the host's new name already ends under the
// old one: open it closes, acknowledged its hold ends, and both ends are due.
func TestTheEndThatARenameOfTheHostBringsIsDueToo(t *testing.T) {
	e := newEnv(t)
	open := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	acked := e.emit(t, codeDown, events.Occurrence{Folder: "api", What: "api is down."})
	if err := e.s.Ack(ctx, acked, "terminal"); err != nil {
		t.Fatal(err)
	}
	other := e.newStore(t, "studio")
	for _, folder := range []string{"web", "api"} {
		if _, err := other.Emit(ctx, codeDown, events.Occurrence{Folder: folder, What: folder + " is down."}); err != nil {
			t.Fatal(err)
		}
	}
	e.given(t, "folder_down web opening", "folder_down api opening", "folder_down web opening", "folder_down api opening")
	if err := e.s.SetHost(ctx, "studio"); err != nil {
		t.Fatal(err)
	}
	for id, state := range map[int64]events.State{open: events.Closed, acked: events.Acknowledged} {
		if ev := find(t, e.list(t, true), id); ev.State != state || ev.Held {
			t.Errorf("after the rename: %+v", ev)
		}
	}
	e.given(t, "folder_down web end", "folder_down api end")
}

func TestARecordEventNeverOpensAndAppearsOnlyOnQuery(t *testing.T) {
	e := newEnv(t)
	a := e.emit(t, codeRefused, events.Occurrence{Folder: "web", What: "A change from web was refused."})
	b := e.emit(t, codeRefused, events.Occurrence{Folder: "web", What: "A change from web was refused."})
	if a == b {
		t.Error("two records were merged; every record is kept")
	}
	if len(e.open(t)) != 0 || len(e.list(t, false)) != 0 {
		t.Error("a record event is listed as open")
	}
	all := e.list(t, true)
	if got := ids(all); !slices.Equal(got, []int64{a, b}) {
		t.Fatalf("query of every event: %v", got)
	}
	if all[0].State != events.Recorded || !all[0].Ended.Equal(t0) {
		t.Errorf("record: %+v", all[0])
	}
	if err := e.s.Ack(ctx, a, "terminal"); !errors.Is(err, events.ErrNotOpen) {
		t.Errorf("acknowledging a record: %v", err)
	}
}

func TestClosedEventsAreDeletedAfterTheRetentionAndOpenEventsNever(t *testing.T) {
	e := newEnv(t)
	open := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	old := e.emit(t, codeRefused, events.Occurrence{What: "refused"})
	closed := e.emit(t, codeDown, events.Occurrence{Folder: "api", What: "api is down."})
	e.clk.Advance(10 * 24 * time.Hour)
	if _, err := e.s.Resolve(ctx, codeDown, "api", ""); err != nil {
		t.Fatal(err)
	}
	held := e.emit(t, codeDown, events.Occurrence{Folder: "db", What: "db is down."})
	if err := e.s.Ack(ctx, held, "terminal"); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(25 * 24 * time.Hour)
	n, err := e.s.PruneClosed(ctx, 30*24*time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("prune: %d, %v", n, err)
	}
	if got := ids(e.list(t, true)); !slices.Equal(got, []int64{open, closed, held}) {
		t.Errorf("after the first sweep: %v (the record %d ended 35 days ago)", got, old)
	}
	e.clk.Advance(10 * 24 * time.Hour)
	if n, err := e.s.PruneClosed(ctx, 30*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("second prune: %d, %v", n, err)
	}
	// An acknowledged event whose cause is still there is what keeps its
	// matter from opening again, so it stays until the cause clears.
	if got := ids(e.list(t, true)); !slices.Equal(got, []int64{open, held}) {
		t.Errorf("an open event, and an acknowledged one whose cause is still there, must stay however old: %v", got)
	}
	if _, err := e.s.Resolve(ctx, codeDown, "db", ""); err != nil {
		t.Fatal(err)
	}
	if n, err := e.s.PruneClosed(ctx, 30*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("third prune: %d, %v", n, err)
	}
	if _, err := e.s.PruneClosed(ctx, 0); err == nil {
		t.Error("a retention of zero was accepted")
	}
}

func TestAnEventOfAnUnknownCodeIsListedAsStored(t *testing.T) {
	e := newEnv(t)
	// A newer version stored an event whose code this version does not know.
	err := e.db.Tx(ctx, func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO events (code, kind, host, folder, what, todo, state, dedupe_key,
			content_key, fields, started_at, updated_at) VALUES ('future_thing', 'action', 'mini', 'web',
			'Something new happened.', 'Look at it.', 'open', '["future_thing","mini","web",""]', '', '', ?, ?)`,
			t0.UnixMilli(), t0.UnixMilli())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	open := e.open(t)
	if len(open) != 1 {
		t.Fatalf("open: %v", ids(open))
	}
	ev := open[0]
	if ev.Known || ev.Code != "future_thing" || ev.Kind != decl.ActionEvent || ev.What != "Something new happened." {
		t.Errorf("unknown event: %+v", ev)
	}
	line := ev.Line()
	for _, part := range []string{"future_thing", "Something new happened: look at it.", "2026-12-12"} {
		if !strings.Contains(line, part) {
			t.Errorf("line %q lacks %q", line, part)
		}
	}
	// It can still be acknowledged.
	if err := e.s.Ack(ctx, ev.ID, "terminal"); err != nil {
		t.Error(err)
	}
}

func TestEachChangeOfAnEventWritesOneOperationalRecord(t *testing.T) {
	e := newEnv(t)
	id := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is still down."})
	e.emit(t, codeRefused, events.Occurrence{What: "refused"})
	if err := e.s.Ack(ctx, id, "terminal"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"events.open", "events.update", "events.record", "events.ack"} {
		recs := e.sink.Find("events", op, "", "")
		if len(recs) != 1 {
			t.Errorf("%s: %d records, want 1", op, len(recs))
			continue
		}
		var code, event bool
		for _, a := range recs[0].Attrs {
			code = code || a.Key == "code" && a.Value.String() != ""
			event = event || a.Key == "event" && a.Value.Int64() > 0
		}
		if !code || !event {
			t.Errorf("%s record lacks the event id or code: %+v", op, recs[0].Attrs)
		}
	}
	if len(e.sink.Find("events", "events.open", "", "web")) != 1 {
		t.Error("the open record does not carry the folder")
	}
}

type output struct {
	got  []events.Event
	fail bool
}

func (o *output) Deliver(_ context.Context, ev events.Event) error {
	o.got = append(o.got, ev)
	if o.fail {
		return errors.New("the output is gone")
	}
	return nil
}

func TestNewActionEventsGoToEveryOutput(t *testing.T) {
	e := newEnv(t)
	a, b := &output{fail: true}, &output{}
	e.s.AddOutput(a)
	e.s.AddOutput(b)
	id := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is still down."})
	e.emit(t, codeRefused, events.Occurrence{What: "refused"})
	e.emit(t, codeRecovered, events.Occurrence{Folder: "api", What: "api is back."})
	for _, o := range []*output{a, b} {
		if len(o.got) != 1 || o.got[0].ID != id {
			t.Errorf("delivered: %+v", o.got)
		}
	}
	if len(e.sink.Find("events", "events.deliver", "event_output_failed", "web")) != 1 {
		t.Error("a failed delivery is not logged with its reason code")
	}
}

func TestAnUndeclaredOrRepeatedCodeIsRefused(t *testing.T) {
	e := newEnv(t)
	stray := events.Define("not_declared", events.Action)
	if _, err := e.s.Emit(ctx, stray, events.Occurrence{What: "x"}); !errors.Is(err, events.ErrUndeclared) {
		t.Errorf("emit of an undeclared code: %v", err)
	}
	if _, err := e.s.Resolve(ctx, stray, "", ""); !errors.Is(err, events.ErrUndeclared) {
		t.Errorf("resolve of an undeclared code: %v", err)
	}
	// Another value with a declared name is not the declared code.
	twin := events.Define("folder_down", events.Record)
	if _, err := e.s.Emit(ctx, twin, events.Occurrence{What: "x"}); !errors.Is(err, events.ErrUndeclared) {
		t.Errorf("emit of a look-alike code: %v", err)
	}
	if _, err := e.s.Emit(ctx, codeDown, events.Occurrence{}); err == nil {
		t.Error("an event without what happened was stored")
	}
	if _, err := events.New(e.db, events.Options{Host: "mini", Codes: []decl.Code{codeDown, twin}}); err == nil {
		t.Error("two codes of one name were accepted")
	}
	// A store without the host name lists events but stores none.
	reader, err := events.New(e.db, events.Options{Codes: testCodes})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Emit(ctx, codeDown, events.Occurrence{What: "x"}); err == nil {
		t.Error("a store without the host name stored an event")
	}
	if _, err := reader.Resolve(ctx, codeDown, "", ""); err == nil {
		t.Error("a store without the host name closed events")
	}
}

func TestRenamingTheHostMovesTheOpenEvents(t *testing.T) {
	e := newEnv(t)
	open := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	closed := e.emit(t, codeDown, events.Occurrence{Folder: "api", What: "api is down."})
	if err := e.s.Ack(ctx, closed, "terminal"); err != nil {
		t.Fatal(err)
	}
	ended := e.emit(t, codeDown, events.Occurrence{Folder: "db", What: "db is down."})
	if err := e.s.Ack(ctx, ended, "terminal"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Resolve(ctx, codeDown, "db", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetHost(ctx, "studio"); err != nil {
		t.Fatal(err)
	}
	all := e.list(t, true)
	if find(t, all, open).Host != "studio" || find(t, all, closed).Host != "studio" ||
		find(t, all, ended).Host != "mini" {
		t.Errorf("after the rename (an acknowledged matter whose cause is still there moves): %+v", all)
	}
	// The moved acknowledgement still holds its matter.
	if again := e.emit(t, codeDown, events.Occurrence{Folder: "api", What: "api is still down."}); again != closed {
		t.Errorf("the acknowledged matter opened %d after the rename", again)
	}
	// The moved event is still the one the same matter finds.
	if again := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is still down."}); again != open {
		t.Errorf("the same matter opened %d beside the moved %d", again, open)
	}
	if n, err := e.s.Resolve(ctx, codeDown, "web", ""); err != nil || n != 1 {
		t.Errorf("resolve after the rename: %d, %v", n, err)
	}
}

func TestEventsAreListedFromADatabaseOpenedReadOnly(t *testing.T) {
	e := newEnv(t)
	id := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	ro, err := store.OpenReadOnly(e.lay.DB(), 2)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	s, err := events.New(ro, events.Options{Codes: testCodes, Clock: e.clk})
	if err != nil {
		t.Fatal(err)
	}
	evs, err := s.Open(ctx)
	if err != nil || len(evs) != 1 || evs[0].ID != id {
		t.Errorf("read-only listing: %v, %v", ids(evs), err)
	}
	if _, err := s.Emit(ctx, codeDown, events.Occurrence{What: "x"}); err == nil {
		t.Error("a read-only store stored an event")
	}
}

func TestEventsChangeInsideTheCallersTransactionAndReachOutputsOnlyAfterItsCommit(t *testing.T) {
	e := newEnv(t)
	out := &output{}
	e.s.AddOutput(out)
	var id int64
	err := e.db.Tx(ctx, func(tx *store.Tx) error {
		var err error
		if id, err = e.s.EmitTx(ctx, tx, codeDown, events.Occurrence{Folder: "web", What: "web is down."}); err != nil {
			return err
		}
		if _, err := e.s.EmitTx(ctx, tx, codeRecovered, events.Occurrence{Folder: "api", What: "api is back."}); err != nil {
			return err
		}
		evs, err := e.s.ListTx(ctx, tx, false)
		if err != nil || len(evs) != 1 {
			t.Errorf("open inside the transaction: %v, %v", ids(evs), err)
		}
		if len(out.got) != 0 || len(e.sink.Find("events", "events.open", "", "web")) != 0 {
			t.Error("an output or the log saw an event before the commit")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.got) != 1 || out.got[0].ID != id {
		t.Errorf("delivered after the commit: %+v", out.got)
	}
	if len(e.sink.Find("events", "events.open", "", "web")) != 1 {
		t.Error("the opening is not recorded after the commit")
	}

	// Every change can join the caller's transaction.
	err = e.db.Tx(ctx, func(tx *store.Tx) error {
		if _, err := e.s.ResolveTx(ctx, tx, codeDown, "web", ""); err != nil {
			return err
		}
		if _, err := e.s.ResolveAllTx(ctx, tx, codeLogin, ""); err != nil {
			return err
		}
		login, err := e.s.EmitTx(ctx, tx, codeLogin, events.Occurrence{What: "The login expires soon."})
		if err != nil {
			return err
		}
		if err := e.s.AckTx(ctx, tx, login, "terminal"); err != nil {
			return err
		}
		if _, err := e.s.PruneClosedTx(ctx, tx, time.Hour); err != nil {
			return err
		}
		return e.s.SetHostTx(ctx, tx, "studio")
	})
	if err != nil {
		t.Fatal(err)
	}

	// A rolled-back transaction leaves no event and reaches no output.
	out.got = nil
	boom := errors.New("boom")
	err = e.db.Tx(ctx, func(tx *store.Tx) error {
		if _, err := e.s.EmitTx(ctx, tx, codeDown, events.Occurrence{Folder: "db", What: "db is down."}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	for _, ev := range e.open(t) {
		if ev.Folder == "db" {
			t.Errorf("a rolled-back event is open: %+v", ev)
		}
	}
	if len(out.got) != 0 || len(e.sink.Find("events", "events.open", "", "db")) != 0 {
		t.Error("a rolled-back event reached an output or the log")
	}
}

func TestContentKeysThatLookAlikeWhenJoinedAreSeparateMatters(t *testing.T) {
	e := newEnv(t)
	a := e.emit(t, codeDown, events.Occurrence{Folder: "web", Key: "x|y", What: "first"})
	b := e.emit(t, codeDown, events.Occurrence{Folder: "web|x", Key: "y", What: "second"})
	if a == b || len(e.open(t)) != 2 {
		t.Errorf("two matters merged: %d and %d, open %v", a, b, ids(e.open(t)))
	}
}

func TestClosingFindsOnlyThisHostsEvents(t *testing.T) {
	e := newEnv(t)
	mine := e.emit(t, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	// Another store over the same database, as after a rename that has not
	// reached every holder yet, records the same folder under another name.
	other := e.newStore(t, "studio")
	theirs, err := other.Emit(ctx, codeDown, events.Occurrence{Folder: "web", What: "web is down."})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := e.s.Resolve(ctx, codeDown, "web", ""); err != nil || n != 1 {
		t.Fatalf("resolve: %d, %v", n, err)
	}
	if got := ids(e.open(t)); !slices.Equal(got, []int64{theirs}) {
		t.Errorf("open %v: closing %d must leave the other host's %d", got, mine, theirs)
	}
}

// Titles of sessions stand in what to do, for the user: they are not handed out.
func TestWhatIsHandedOutNamesNoSessionByItsTitle(t *testing.T) {
	full := events.Define("session_open_failed", events.Action, events.Says("", "Service full.", "Close idle sessions, such as {idle:address}."), events.Says("none", "Service full.", "Close idle sessions."))
	e := newEnvWith(t, full)
	e.emit(t, full, events.Occurrence{Folder: "web", Fields: map[string]string{"idle": "mini/web/3 (Pay :) roll, Jane)"}})
	e.emit(t, full, events.Occurrence{Folder: "api", Form: "none"})
	due := e.given(t, "session_open_failed web opening", "session_open_failed api opening")
	if a, b := due[0].Text(), due[1].Text(); a != "Service full." || b != "Service full: close idle sessions." {
		t.Errorf("handed out: %q, %q", a, b)
	}
	if ev := e.open(t)[0]; !strings.Contains(ev.Text(), "Jane") {
		t.Errorf("the user sees %q", ev.Text())
	}
}
