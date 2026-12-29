package versions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"nestbox/internal/api"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/formone"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/nestbox"
)

// modules are the core's tables and those of the versions, as they were in the
// release before or as this version has them.
func modules(former bool) []store.Module {
	c := decl.New(core.ModuleName)
	core.Declare(c)
	if former {
		return append(formone.Gone(), store.Module{Name: c.Module(), Migrations: c.Migrations()[:formone.Migrations["core"]]})
	}
	v := decl.New(Name)
	New(Options{}).Declare(v)
	return []store.Module{{Name: c.Module(), Migrations: c.Migrations()}, {Name: v.Module(), Migrations: v.Migrations()}}
}

// formerData makes the database of the release before in lay, with the rows that the
// statements write.
func formerData(t *testing.T, lay layout.Layout, statements ...string) {
	t.Helper()
	db, err := store.Open(lay, store.Options{Reader: 1, Version: formone.Version, Clock: clocktest.New(coretest.Start),
		OwnTables: true}) // what a conversion begins with is no copy
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(modules(true)...); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	do(t, lay, statements...)
}

func do(t *testing.T, lay layout.Layout, statements ...string) {
	t.Helper()
	db := open(t, lay)
	for _, q := range statements {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func open(t *testing.T, lay layout.Layout) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// working is what the converter works with here, and what it recorded.
type working struct {
	decl.Conversion
	tx    *sql.Tx
	lines []string
	said  []string
}

func (w *working) Tx() *sql.Tx { return w.tx }
func (w *working) Changed(what, entry, text string, _ bool) {
	w.lines = append(w.lines, what+" "+entry)
	w.said = append(w.said, text)
}

// convert brings the database of lay to this version's form and gives what was
// recorded of what could not be kept.
func convert(t *testing.T, lay layout.Layout) []string {
	t.Helper()
	w := &working{}
	_, err := store.Convert(context.Background(), lay.DB(), store.Conversion{Reader: store.Form, Version: "0.5.0", Modules: modules(false),
		Step: func(tx *sql.Tx, _ int) error {
			w.tx = tx
			return convertRows.Run(w)
		}})
	if err != nil {
		t.Fatal(err)
	}
	return w.lines
}

func dataIn(t *testing.T) layout.Layout {
	t.Helper()
	return layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
}

func texts(t *testing.T, lay layout.Layout, q string) []string {
	t.Helper()
	rows, err := open(t, lay).Query(q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

const itemsText = `SELECT kind || ' ' || name || ' ' || version || ' ' || state || ' ' || reason || ' ' || sha256 || ' ' || placed_at || ' ' ||
	verified_at || ' ' || ran_here || ' ' || held_by || ' ' || asked FROM versions_items ORDER BY kind, version`

// Every state of a version, of either kind, with all that is known of it.
func TestEachVersionOfTheModulesBeforeKeepsWhatIsKnownOfIt(t *testing.T) {
	t.Parallel()
	lay := dataIn(t)
	formerData(t, lay,
		`INSERT INTO claudever_state (id, active) VALUES (1, '2.1.350')`,
		`INSERT INTO claudever_versions VALUES ('2.1.350', 'active', '', 'aa', 10001, 1, '', 0, 0), ('2.1.349', 'verified', 'damaged', 'bb', 10002, 1, '', 0, 0),
			('2.1.351', 'canary', '', 'cc', 10003, 0, '', 0, 0), ('2.1.352', 'downloading', '', '', 0, 0, '', 1, 1), ('2.1.340', 'bad', 'did_not_run', 'dd', 10004, 0, '', 0, 0),
			('2.1.341', 'bad', 'not_online', '', 0, 0, '', 0, 0), ('2.1.342', 'bad', 'unverified', '', 0, 0, '', 0, 0), ('2.1.343', 'held', 'limited', 'ee', 10005, 1, '0.4.1', 0, 0),
			('2.1.344', 'held', 'no_hook_signal', '', 0, 0, '0.4.0', 0, 0), ('2.1.345', 'held', 'capability', '', 0, 0, '0.4.1', 0, 0),
			('2.1.346', 'held', 'login_invalid', '', 0, 0, '0.4.1', 0, 0), ('2.1.347', 'odd', '', '', 0, 0, '', 0, 0), ('2.1.348', 'active', '', '', 0, 0, '', 0, 0)`,
		`INSERT INTO selfupdate_state (id, warden_version, forced, forced_now, forced_by) VALUES (1, '0.4.1', '0.5.0', 1, '{"type":"terminal"}')`,
		`INSERT INTO selfupdate_versions VALUES ('0.4.1', 'placed', '', 'a1', 1001), ('0.4.0', 'placed', '', 'a0', 1000), ('0.3.9', 'bad', 'convert_failed', 'b0', 999),
			('0.4.9', 'refused', 'bad_signature', '', 0), ('0.4.8', 'odd', '', '', 0)`,
		`INSERT INTO holds VALUES ('web', 'claudever', 'claude_unavailable', 5), ('web', 'login', 'login_invalid', 6)`)
	lines := convert(t, lay)
	want := []string{
		"claude claude 2.1.340 bad did_not_run dd 0 10004 0  ", "claude claude 2.1.341 bad not_online  0 0 0  ", "claude claude 2.1.342 bad unverified  0 0 0  ",
		"claude claude 2.1.343 held limited ee 0 10005 1 0.4.1 ", "claude claude 2.1.344 held no_hook_signal  0 0 0 0.4.0 ",
		"claude claude 2.1.345 held capability  0 0 0 0.4.1 ", "claude claude 2.1.346 held login_invalid  0 0 0 0.4.1 ",
		"claude claude 2.1.348 verified   0 0 0  ", "claude claude 2.1.349 verified damaged bb 0 10002 1  ",
		"claude claude 2.1.350 in_use  aa 0 10001 1  ", "claude claude 2.1.351 verified  cc 0 10003 0  ",
		"nestbox nestbox 0.3.9 bad convert_failed b0 999000 0 0  ", "nestbox nestbox 0.4.0 verified  a0 1000000 0 0  ",
		"nestbox nestbox 0.4.1 in_use  a1 1001000 0 0  ", "nestbox nestbox 0.4.9 refused bad_signature  0 0 0  "}
	if got := texts(t, lay, itemsText); !slices.Equal(got, want) {
		t.Errorf("the versions are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if want := []string{"claudever_versions 2.1.352", "claudever_versions 2.1.347", "selfupdate_state 0.5.0", "selfupdate_versions 0.4.8"}; !slices.Equal(lines, want) {
		t.Errorf("recorded %q, want %q", lines, want)
	}
	if got := texts(t, lay, `SELECT module || ' ' || reason || ' ' || since FROM holds ORDER BY since`); !slices.Equal(got, []string{"versions claude_unavailable 5", "login login_invalid 6"}) {
		t.Errorf("the holds are %q", got)
	}
	if got := texts(t, lay, `SELECT name FROM sqlite_master WHERE name LIKE 'claudever%' OR name LIKE 'selfupdate%' UNION SELECT module FROM schema WHERE module IN ('claudever', 'selfupdate')`); len(got) != 0 {
		t.Errorf("left of the modules before: %q", got)
	}
}

// How the checks stand comes over with every outcome there was, the times of
// nestbox's in the unit of the others; what served an update under way does not.
func TestHowTheChecksStoodComesOverWithEachOutcome(t *testing.T) {
	t.Parallel()
	const q = `SELECT channel || '|' || in_use || '|' || in_use_since || '|' || previous || '|' || last_check_at || '|' || last_outcome || '|' || last_reason || '|' ||
		last_found || '|' || last_success_at || '|' || failing_since || '|' || waiting_since || '|' || waits || '|' || rollout || '|' || last_switch FROM versions_checks WHERE kind = `
	for former, want := range map[string]string{"": "|", "up_to_date": "up_to_date|", "new_version": "new_version|fetch_failed", "new_version_waits": "new_version|",
		"below_minimum": "refused|below_minimum", "failed": "check_failed|"} {
		lay := dataIn(t)
		formerData(t, lay, `INSERT INTO claudever_state (id, channel, active, previous, rollout, last_check_at, last_outcome, last_success_at, failing_since, last_found)
			VALUES (1, 'stable', '2.1.350', '2.1.349', '{"version":"2.1.351","stage":"canary"}', 20001, '`+former+`', 20002, 20003, '2.1.351')`)
		lines := convert(t, lay)
		if got := texts(t, lay, q+`'claude'`); !slices.Equal(got, []string{"stable|2.1.350|0|2.1.349|20001|" + want + "|2.1.351|20002|20003|0|||"}) {
			t.Errorf("%q: %q", former, got)
		}
		if !slices.Equal(lines, []string{"claudever_state 2.1.351"}) {
			t.Errorf("recorded %q", lines)
		}
	}
	for former, want := range map[string]string{"": "|", "current": "up_to_date|", "new": "new_version|", "failed": "check_failed|", "clash": "waiting|extension",
		"waiting": "waiting|conversion", "no_key": "not_checked|", "refused": "refused|", "bad": "bad|"} {
		lay := dataIn(t)
		formerData(t, lay, `INSERT INTO selfupdate_state (id, last_check_at, last_outcome, last_success_at, failing_since, warden_version, updated_at, prev_warden,
			keeper_wait_since, previous_bin, last_found, waiting, switch_told) VALUES (1, 2001, '`+former+`', 2002, 2003, '0.4.1', 2004, '0.4.0', 2005, '0.4.0', '0.5.0', '0.5.0 0.4.2 0.4.3', 'sw-1')`)
		convert(t, lay)
		waits := `{"version":"0.5.0","minimum":"0.4.2","first":"0.4.3","reason":"conversion"}`
		if got := texts(t, lay, q+`'nestbox'`); !slices.Equal(got, []string{"|0.4.1|2004000|0.4.0|2001000|" + want + "|0.5.0|2002000|2003000|0|" + waits + "||"}) {
			t.Errorf("%q: %q", former, got)
		}
	}
}

// The release before the last one of the former form kept less, a host that was
// never started nothing, and either converts.
func TestWhatAnEarlierReleaseDidNotKeepIsLeftOut(t *testing.T) {
	t.Parallel()
	lay := dataIn(t)
	formerData(t, lay, `INSERT INTO selfupdate_state (id, warden_version, last_outcome) VALUES (1, '0.4.0', 'current')`,
		`ALTER TABLE selfupdate_state DROP COLUMN waiting`, `ALTER TABLE selfupdate_state DROP COLUMN forced_by`, `ALTER TABLE selfupdate_state DROP COLUMN switch_told`,
		`INSERT INTO selfupdate_versions (version, state) VALUES ('0.4.0', 'placed')`)
	convert(t, lay)
	if got := texts(t, lay, `SELECT in_use || ' ' || last_outcome || waits FROM versions_checks`); !slices.Equal(got, []string{"0.4.0 up_to_date"}) {
		t.Errorf("the checks are %q", got)
	}
	if got := texts(t, lay, `SELECT version || ' ' || state FROM versions_items`); !slices.Equal(got, []string{"0.4.0 in_use"}) {
		t.Errorf("the versions are %q", got)
	}
	lay = dataIn(t)
	formerData(t, lay)
	if lines := convert(t, lay); len(lines) != 0 || len(texts(t, lay, `SELECT version FROM versions_items`)) != 0 || len(texts(t, lay, `SELECT kind FROM versions_checks`)) != 0 {
		t.Errorf("made of nothing: %q", lines)
	}
}

func TestTheClaudeCodeInUseIsReadFromEitherForm(t *testing.T) {
	t.Parallel()
	inUse := func(lay layout.Layout) string {
		t.Helper()
		tx, err := open(t, lay).Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		v, err := ClaudeInUse(tx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	lay := dataIn(t)
	formerData(t, lay)
	if v := inUse(lay); v != "" {
		t.Errorf("of a host with none: %q", v)
	}
	do(t, lay, `INSERT INTO claudever_state (id, active) VALUES (1, '2.1.350')`, `INSERT INTO selfupdate_state (id, warden_version) VALUES (1, '0.4.1')`)
	if v := inUse(lay); v != "2.1.350" {
		t.Errorf("of the form before: %q", v)
	}
	convert(t, lay)
	if v := inUse(lay); v != "2.1.350" {
		t.Errorf("of this form: %q", v)
	}
	do(t, lay, `DROP TABLE versions_checks`)
	if v := inUse(lay); v != "" {
		t.Errorf("without a table: %q", v)
	}
}

const (
	usedV, triedV = "2.1.350", "2.1.351"
	platform      = "linux-x64"
)

// idle says that no folder is busy.
type idle struct{ c core.Core }

func (*idle) Name() string       { return "idle" }
func (*idle) Declare(*decl.Decl) {}
func (x *idle) Start(c core.Core) error {
	x.c = c
	for _, f := range c.Facts().Folders() {
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), false))
	}
	return nil
}

// tables is a module with the tables of the versions alone.
type tables struct{ c core.Core }

func (*tables) Name() string              { return Name }
func (*tables) Declare(d *decl.Decl)      { items.Declare(d) }
func (x *tables) Start(c core.Core) error { x.c = c; return nil }

func program(v string) []byte { return []byte("#!/bin/sh\necho " + v + "\n") }

// What was under way or set aside when the data was converted begins nothing by
// itself: neither is a site asked nor a service moved before the next check is due,
// which then takes up what there is.
func TestTheFirstStartAfterTheConversionBeginsNoUpdateOfItsOwn(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	checked := coretest.Start.Add(-time.Hour)
	ms, s := fmt.Sprint(checked.UnixMilli()), fmt.Sprint(checked.Unix())
	state := func(rollout, outcome string) string {
		return `INSERT INTO claudever_state (id, channel, active, rollout, last_check_at, last_success_at, last_outcome, last_found)
			VALUES (1, 'latest', '` + usedV + `', '` + rollout + `', ` + ms + `, ` + ms + `, '` + outcome + `', '` + triedV + `')`
	}
	versions := func(state, reason string, more string) string {
		return `INSERT INTO claudever_versions VALUES ('` + usedV + `', 'active', '', '', 1, 1, '', 0, 0), ('` + triedV + `', '` + state + `', '` + reason + `', '', 1, 0, ` + more + `)`
	}
	under := `{"version":"` + triedV + `","previous":"` + usedV + `","stage":"canary","moving":"web","at":"2026-12-01T08:59:00Z","switched":["web"],"waiting":"2026-12-01T08:59:00Z","started_at":"2026-12-01T08:59:00Z"}`
	for name, c := range map[string]struct {
		rows []string
		then string // the Claude Code of the first service once the next check is over
	}{
		"a rollout under way":     {[]string{state(under, "new_version"), versions("canary", "", "'', 0, 0")}, triedV},
		"one that waits for idle": {[]string{state(strings.Replace(under, `"at":"2026-12-01T08:59:00Z","switched":["web"],`, "", 1), "new_version"), versions("canary", "", "'', 0, 0")}, triedV},
		"a rollback under way":    {[]string{state(strings.Replace(under, `"canary"`, `"rollback"`, 1), "new_version"), versions("bad", "not_online", "'', 0, 0")}, usedV},
		"a download":              {[]string{state("", "new_version"), versions("downloading", "", "'', 1, 1")}, triedV},
		"found, not fetched":      {[]string{state("", "new_version_waits")}, triedV},
		"did not run":             {[]string{state("", "new_version"), versions("bad", "did_not_run", "'', 0, 0")}, usedV},
		"unverified":              {[]string{state("", "new_version"), versions("bad", "unverified", "'', 0, 0")}, usedV},
		"held by this version":    {[]string{state("", "new_version"), versions("held", "limited", "'0.5.0', 0, 0")}, usedV},
		"held by the one before":  {[]string{state("", "new_version"), versions("held", "no_hook_signal", "'0.4.1', 0, 0")}, triedV},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sites, own := fakerelease.NewClaude(t), fakerelease.NewNestbox(t)
			for _, v := range []string{usedV, triedV} {
				sites.AddVersion(t, v, platform, program(v))
			}
			sites.SetChannel("latest", triedV)
			own.Publish("0.5.1", []byte("#!/bin/sh\necho nestbox 0.5.1\n"))
			m := New(Options{Nestbox: []nestbox.Option{nestbox.WithSite(own.URL, fakerelease.NestboxRepo, own.Pub, own.Client())}, Claude: []claude.Option{
				claude.WithDist(func(c core.Core) (download.Dist, error) {
					return download.New(sites.Config(t, c.Layout(), platform, c.Clock(), c.Log()))
				}),
				claude.WithNeeds(func(*settings.Set) []claudecheck.Need { return nil }),
				claude.WithClaude(func(_ core.Core, exe string) (claudecli.Claude, error) {
					return coretest.NewFakeClaude(filepath.Base(filepath.Dir(exe))), nil
				})}})
			host := &idle{}
			h := coretest.New(t, coretest.Options{Version: "0.5.0", Reader: store.Form, Folders: []string{"web"}, Before: func(lay layout.Layout) {
				formerData(t, lay, append(c.rows, `INSERT INTO selfupdate_state (id, warden_version, last_check_at, last_success_at, last_outcome, last_found, waiting,
					forced, forced_now, forced_by) VALUES (1, '0.4.1', `+s+`, `+s+`, 'waiting', '0.5.0', '0.5.0 0.5.0', '0.5.0', 1, '{"type":"terminal"}')`)...)
				convert(t, lay)
				for _, v := range []string{usedV, triedV} {
					if err := os.MkdirAll(filepath.Dir(lay.ClaudeExe(v)), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(lay.ClaudeExe(v), program(v), 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}}, host, m)
			h.Settle()
			runs := func() string {
				specs, _, _ := h.Keeper.State()
				first := h.Layout.ClaudeVersionOf(specs[ipc.Folder("web")].Exe)
				if e := h.Layout.ClaudeVersionOf(specs[ipc.Folder(core.EntryFolder)].Exe); e != first && first == usedV {
					return e
				}
				return first
			}
			host.c.Notify(core.NotifySweep, nil)
			h.Settle()
			asked := func() int { return sites.Hits("/latest") + own.Hits("0.5.1", "SHA256SUMS") }
			h.Advance(day - 2*time.Hour)
			if n := asked(); n != 0 || runs() != usedV || len(h.Keeper.Sent(ipc.TypeUpgradeWarden))+len(h.Keeper.Sent(ipc.TypeUpgradeKeeper))+len(h.Keeper.Sent(ipc.TypeSwitch)) != 0 {
				t.Fatalf("before a check was due: %d questions to the sites, the services run %s", n, runs())
			}
			h.Advance(time.Hour + time.Minute)
			if sites.Hits("/latest") == 0 || own.Hits("0.5.1", "SHA256SUMS") == 0 || runs() != c.then {
				t.Errorf("once it was due: Claude Code asked %d times, nestbox %d, the services run %s, want %s", sites.Hits("/latest"), own.Hits("0.5.1", "SHA256SUMS"), runs(), c.then)
			}
			if strings.Contains(strings.Join(c.rows, " "), "canary") && sites.Hits("/"+triedV+"/"+platform+"/claude") != 0 {
				t.Error("the version that was being tried is fetched again")
			}
			var u coredecl.UpdateReply
			h.Decode(h.Call(coretest.Terminal(), false, coredecl.OpUpdate, nil), &u)
			if len(u.Parts) != 2 || u.Parts[0].Key != "claude" || u.Parts[1].Key != "nestbox" {
				t.Errorf("the answer has the parts %+v", u.Parts)
			}
		})
	}
}

// A stored value that cannot be read is left out; the rest of the row and every
// other row count, and the warden starts.
func TestAStoredValueThatCannotBeReadHoldsNothingUp(t *testing.T) {
	t.Parallel()
	m := New(Options{Nestbox: []nestbox.Option{nestbox.WithoutKeys()}, Claude: []claude.Option{
		claude.WithDist(func(core.Core) (download.Dist, error) { return nil, os.ErrNotExist })}})
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Reader: store.Form, Folders: []string{"web"}, Before: func(lay layout.Layout) {
		formerData(t, lay, `INSERT INTO claudever_state (id, active) VALUES (1, '`+usedV+`')`, `INSERT INTO claudever_versions (version, state) VALUES ('`+usedV+`', 'active')`,
			`INSERT INTO selfupdate_state (id, warden_version) VALUES (1, '0.5.0')`, `INSERT INTO selfupdate_versions (version, state) VALUES ('0.4.9', 'bad')`)
		convert(t, lay)
		do(t, lay, `UPDATE versions_checks SET waits = '{', last_switch = '[]', rollout = '7'`, `UPDATE versions_items SET asked = '{"by":4}'`)
	}}, m)
	h.Settle()
	if v := h.W.Facts().ClaudeInUse(); v != usedV {
		t.Errorf("%q is in use", v)
	}
	if n := len(h.Logs.Find(Name, "versions.rows", "", "")); n < 4 {
		t.Errorf("%d values are named in the log", n)
	}
	h.W.Close()
	if got := texts(t, h.Layout, `SELECT version || ' ' || state FROM versions_items ORDER BY kind, version`); !slices.Equal(got, []string{usedV + " in_use", "0.4.9 bad"}) {
		t.Errorf("the versions are %q", got)
	}
}

// A request that is complete and a switch that was going back are not told as what
// goes on.
func TestTheRecordSaysOnlyWhatWasUnderWay(t *testing.T) {
	t.Parallel()
	lay := dataIn(t)
	formerData(t, lay, `INSERT INTO claudever_state (id, active, rollout) VALUES (1, '2.1.350', '{"version":"2.1.351","stage":"rollback"}')`,
		`INSERT INTO claudever_versions (version, state) VALUES ('2.1.351', 'bad')`, `INSERT INTO selfupdate_state (id, warden_version, forced) VALUES (1, '0.4.1', '0.4.1')`)
	w := &working{}
	if _, err := store.Convert(context.Background(), lay.DB(), store.Conversion{Reader: store.Form, Version: "0.5.0", Modules: modules(false),
		Step: func(tx *sql.Tx, _ int) error { w.tx = tx; return convertRows.Run(w) }}); err != nil {
		t.Fatal(err)
	}
	if len(w.said) != 1 || !strings.HasPrefix(w.said[0], "The services were going back from it") {
		t.Errorf("recorded %q: %q", w.lines, w.said)
	}
}

// Both kinds are in the same tables; each has its own rows only.
func TestEachKindReadsAndDeletesItsOwnRows(t *testing.T) {
	t.Parallel()
	x := &tables{}
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Folders: []string{"web"}}, x)
	c := x.c
	rows := map[string]*items.Rows{items.Claude: items.Of(items.Claude, c.Log()), items.Nestbox: items.Of(items.Nestbox, c.Log())}
	err := c.Tx(func(tx *store.Tx) error {
		for kind, r := range rows {
			if err := r.Put(tx, "1.0.0", &items.Item{State: items.InUse, Reason: kind}); err != nil {
				return err
			}
			if err := r.PutChecks(tx, items.Checks{InUse: kind}); err != nil {
				return err
			}
		}
		if err := rows[items.Claude].Put(tx, "1.0.0", nil); err != nil {
			return err
		}
		mine, err := rows[items.Claude].Items(tx)
		other, err2 := rows[items.Nestbox].Items(tx)
		checks, _, err3 := rows[items.Claude].Checks(tx)
		if len(mine) != 0 || len(other) != 1 || other["1.0.0"].Reason != items.Nestbox || checks.InUse != items.Claude {
			t.Errorf("claude has %+v and %+v, nestbox %+v", mine, checks, other)
		}
		return errors.Join(err, err2, err3)
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Settle()
}

// Every outcome that the conversion or an earlier warden of this form stored is read
// as a word that every view knows, a version that could not be fetched as a check that
// failed; and what an answer says of it is one of these too.
func TestEveryStoredOutcomeIsReadAsAWordOfOneSet(t *testing.T) {
	t.Parallel()
	x := &tables{}
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Folders: []string{"web"}}, x)
	for stored, want := range map[[2]string][2]string{
		{"", ""}: {}, {"up_to_date", ""}: {"up_to_date", ""}, {"new_version", ""}: {"new_version", ""},
		{"new_version", "fetch_failed"}: {"check_failed", "fetch_failed"}, {"refused", "below_minimum"}: {"refused", "below_minimum"},
		{"refused", ""}: {"refused", ""}, {"bad", ""}: {"bad", ""}, {"check_failed", ""}: {"check_failed", ""},
		{"waiting", "extension"}: {"waiting", "extension"}, {"waiting", "conversion"}: {"waiting", "conversion"}, {"not_checked", ""}: {"not_checked", ""},
		{"new_version_waits", ""}: {}, {"clash", ""}: {}, {"no_key", ""}: {}, {"switching", ""}: {},
	} {
		r := items.Of(items.Nestbox, x.c.Log())
		err := x.c.Tx(func(tx *store.Tx) error {
			if err := r.PutChecks(tx, items.Checks{Outcome: stored[0], Reason: stored[1]}); err != nil {
				return err
			}
			c, _, err := r.Checks(tx)
			if c.Outcome != want[0] || c.Reason != want[1] {
				t.Errorf("%q is read as %q, %q", stored, c.Outcome, c.Reason)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	h.Settle()
}

// With check the answer comes once both looks have ended, whichever takes longer.
func TestTheVersionQueryWaitsForBothLooks(t *testing.T) {
	t.Parallel()
	site := fakerelease.NewClaude(t)
	site.SetChannel("latest", triedV)
	m := New(Options{Nestbox: []nestbox.Option{nestbox.WithoutKeys()}, Claude: []claude.Option{
		claude.WithDist(func(c core.Core) (download.Dist, error) {
			return download.New(site.Config(t, c.Layout(), platform, c.Clock(), c.Log()))
		})}})
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Reader: store.Form, Before: func(lay layout.Layout) {
		formerData(t, lay, `INSERT INTO claudever_state (id, active, last_check_at, last_outcome) VALUES (1, '`+usedV+`', `+fmt.Sprint(coretest.Start.UnixMilli())+`, 'up_to_date')`,
			`INSERT INTO claudever_versions (version, state) VALUES ('`+usedV+`', 'active')`)
		convert(t, lay)
	}}, m)
	h.Settle()
	var v api.VersionForm
	h.Decode(h.Call(coretest.Terminal(), true, OpVersion, VersionArgs{Check: true}), &v)
	if v.ClaudeCode == nil || v.ClaudeCode.Outcome != api.OutcomeNewVersion || v.ClaudeCode.Available != triedV || site.Hits("/latest") != 1 {
		t.Errorf("%+v, asked %d times", v.ClaudeCode, site.Hits("/latest"))
	}
}
