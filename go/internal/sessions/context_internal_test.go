package sessions

import (
	"context"
	"encoding/json"
	"nestbox/internal/ccsettings"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

func TestContextUseOfAFigureWithinItsWindowAndOfAnUnknownModel(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	u := contextUse(windowConf{}, "claude-opus-4-6", 150_000, at)
	if u.WindowTokens == nil || *u.WindowTokens != 200_000 || *u.Percent != 75 || u.WindowSource != "default" {
		t.Errorf("within the window: %+v", u)
	}
	u = contextUse(windowConf{}, "claude-unheard-9", 10, at)
	if u.WindowTokens != nil || u.Percent != nil || u.WindowSource != "unknown" || u.UsedTokens != 10 {
		t.Errorf("unknown model: %+v", u)
	}
	u = contextUse(windowConf{env: "300000"}, "claude-opus-4-8", 450_000, at)
	if u.WindowTokens == nil || *u.WindowTokens != 1_000_000 || *u.Percent != 45 || u.WindowSource != "raised" {
		t.Errorf("raised: %+v", u)
	}
}

func TestTheVariableOfALaunchEnvironmentIsTheLastEntryOfThatName(t *testing.T) {
	t.Parallel()
	env := []string{"A=1", "CLAUDE_CODE_AUTO_COMPACT_WINDOW=1", "CLAUDE_CODE_AUTO_COMPACT_WINDOW=300000", "XCLAUDE_CODE_AUTO_COMPACT_WINDOW=9"}
	if got := envValue(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW"); got != "300000" {
		t.Errorf("got %q", got)
	}
	if envValue(nil, "X") != "" {
		t.Error("an empty environment has a value")
	}
}

func TestTheSessionsTableGainsItsEndTimeAndLastSignalColumnsFilledFromTheRowsAlreadyThere(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	db, err := store.Open(lay, store.Options{Reader: 1, Version: "t"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(store.Module{Name: Name, Migrations: migrations[:2]}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	err = db.Tx(ctx, func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO sessions (id, folder, kind, state, activity, track, created, updated) VALUES
			('a', 'web', 'service', 'active', 'idle', '{"LastSignal":"Stop","LastSignalAt":"2026-12-01T10:00:00Z"}', 1, 5000),
			('b', 'web', 'service', 'ended', 'idle', '{}', 1, 7000)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(store.Module{Name: Name, Migrations: migrations}); err != nil {
		t.Fatal(err)
	}
	got := map[string][3]any{}
	err = db.Tx(ctx, func(tx *store.Tx) error {
		rs, err := tx.Query(`SELECT id, ended, last_signal_at, last_signal FROM sessions`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var id, kind string
			var ended, at int64
			if err := rs.Scan(&id, &ended, &at, &kind); err != nil {
				return err
			}
			got[id] = [3]any{ended, at, kind}
		}
		return rs.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	wantAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).UnixMilli()
	if got["a"] != [3]any{int64(0), wantAt, "Stop"} {
		t.Errorf("active row %v", got["a"])
	}
	if got["b"] != [3]any{int64(7000), int64(0), ""} {
		t.Errorf("ended row %v: its end time is the row's last save, no signal is known", got["b"])
	}
}

func TestTheWindowVariableComesFromTheLaunchSpecElseFromAnEnvBlockOfTheSettings(t *testing.T) {
	t.Parallel()
	eff := ccsettings.Effective{Settings: []ccsettings.Setting{
		{Path: "env." + ccsettings.WindowEnvVar, Value: json.RawMessage(`"300000"`)}}}
	if got := windowEnv("", eff); got != "300000" {
		t.Errorf("from the settings: %q", got)
	}
	if got := windowEnv("250000", eff); got != "250000" {
		t.Errorf("the launch spec's value: %q", got)
	}
	if got := windowEnv("", ccsettings.Effective{}); got != "" {
		t.Errorf("none: %q", got)
	}
}

func TestAContextPercentIsRoundedOnceAndShownAsComputed(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 18, 1, 30, 42, 0, time.UTC)
	u := contextUse(windowConf{env: "400000"}, "claude-opus-4-8", 73_291, at)
	if u.Percent == nil || *u.Percent != 18.3 {
		t.Fatalf("73,291 of 400,000: %+v", u)
	}
	text := listText(ListReply{Sessions: []Entry{{Address: "box/entry/1", Context: u}}})
	if !strings.Contains(text, "context 73k (18.3%)") {
		t.Errorf("tool text:\n%s", text)
	}
}

func TestTheFirstWordsOfAMessageAreCutAtAWordWithinTheLimit(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"short":                                       "short",
		"  spaced   out\nwords ":                      "spaced out words",
		"abcdefghij abcdefghij abcdefghij abc":        "abcdefghij abcdefghij abcdefghij abc",
		"abcdefghij abcdefghij abcdefghij abcdefghij": "abcdefghij abcdefghij abcdefghij",
	}
	cases[strings.Repeat("\u00e9", 45)] = strings.Repeat("\u00e9", 40) // counted in characters, not bytes
	for in, want := range cases {
		if got := firstWords(in, titleFirstWords); got != want {
			t.Errorf("firstWords(%q) = %q, want %q", in, got, want)
		}
	}
}
