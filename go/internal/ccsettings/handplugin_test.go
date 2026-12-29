package ccsettings_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	. "nestbox/internal/ccsettings"
	"nestbox/internal/clocktest"
	"nestbox/internal/fakeclaude"
)

const (
	handMarket = "/d/plugin-market"
	knownThere = `"extraKnownMarketplaces": {"nestbox-local": {"source": {"source": "directory", "path": "/d/plugin-market"}}}`
	others     = `"model": "opus", "enabledPlugins": {"other@market": true}, "extraKnownMarketplaces": {"market": {"source": {"source": "github", "repo": "a/b"}}}`
)

// handStates are what the user settings can hold of the plugin.
var handStates = map[string]string{
	"no file":              "",
	"nothing":              `{}`,
	"nothing, keys there":  `{"enabledPlugins": {}, "extraKnownMarketplaces": {}}`,
	"nothing among others": `{` + others + `}`,
	"known":                `{` + knownThere + `}`,
	"installed and off":    `{` + knownThere + `, "enabledPlugins": {"nestbox@nestbox-local": false}}`,
	"on":                   `{` + knownThere + `, "enabledPlugins": {"nestbox@nestbox-local": true, "other@market": false}}`,
	"named from nowhere":   `{"enabledPlugins": {"nestbox@nestbox-local": true}}`,
	"on, with more to it": `{"extraKnownMarketplaces": {"nestbox-local": {"source": {"source": "directory", "path": "/other"}, "autoUpdate": true}},
		"enabledPlugins": {"nestbox@nestbox-local": true}}`,
}

func isOn(state string) bool { return strings.HasPrefix(state, "on") }

func handFile(t *testing.T, holds string) string {
	t.Helper()
	at := filepath.Join(t.TempDir(), "settings.json")
	if holds != "" {
		if err := os.WriteFile(at, []byte(holds), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return at
}

func handState(t *testing.T, at string) HandPlugin {
	t.Helper()
	s, err := ReadHandPlugin(at)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func meansOf(t *testing.T, at string) (m map[string]any) {
	t.Helper()
	b, err := os.ReadFile(at)
	if err != nil {
		return map[string]any{}
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Sessions opened by hand are given the plugin, or it is taken from them, and what the
// settings held before is put back, from each state and a second time too. Nothing else
// in the settings is touched, and no command is run that has nothing to do.
func TestThePluginIsTurnedOnAndOffAndPutBackFromEachState(t *testing.T) {
	t.Parallel()
	for name, holds := range handStates {
		for _, on := range []bool{true, false} {
			at := handFile(t, holds)
			var said []string
			h := HandPluginChange{UserSettings: at, Market: handMarket, Run: func(_ context.Context, args ...string) error {
				said = append(said, strings.Join(args, " "))
				return fakeclaude.Plugin(at, args...)
			}}
			before, was := meansOf(t, at), handState(t, at)
			if was.On() != isOn(name) {
				t.Errorf("%s reads as %+v", name, was)
			}
			for range 2 {
				said = nil
				want := was.Turned(on)
				told := handState(t, at).Commands(want, handMarket)
				if _, err := h.Apply(context.Background(), want); err != nil {
					t.Fatalf("%s, on %v: %v", name, on, err)
				}
				if s := handState(t, at); s.On() != on || !on && s.Any() {
					t.Errorf("%s, on %v: %+v", name, on, s)
				}
				if got := len(told); got != len(said) {
					t.Errorf("%s, on %v: %d commands are named, and %q run", name, on, got, said)
				}
				for i := range said {
					if said[i] != strings.Join(told[i], " ") {
						t.Errorf("%s, on %v: %q is named and %q run", name, on, told[i], said[i])
					}
				}
				if _, err := h.Apply(context.Background(), want); err != nil || len(said) != len(told) {
					t.Errorf("%s, on %v, again: %q %v", name, on, said, err)
				}
				if _, err := h.Apply(context.Background(), was); err != nil {
					t.Fatalf("%s, on %v, back: %v", name, on, err)
				}
				if err := was.Restore(context.Background(), clocktest.New(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)), nil, at); err != nil {
					t.Fatalf("%s, on %v, back: %v", name, on, err)
				}
				if after := meansOf(t, at); !reflect.DeepEqual(after, before) {
					t.Errorf("%s, on %v and back:\n%v\nwant\n%v", name, on, after, before)
				}
			}
		}
	}
}

// A command that fails leaves the settings where they are, and the next try goes on from
// there; one that was cut off after its work, or that says it is done already, is no
// failure; one that says it is through and shows nothing is.
func TestACommandOfThePluginThatFailsIsJudgedByTheSettings(t *testing.T) {
	t.Parallel()
	at := handFile(t, `{}`)
	fails, does := map[string]bool{"install": true}, true
	var said []string
	h := HandPluginChange{UserSettings: at, Market: handMarket, Run: func(_ context.Context, args ...string) error {
		said = append(said, args[0])
		if fails[args[0]] && does {
			return errors.New("claude plugin " + args[0] + " exited 1: no")
		}
		if !does {
			return nil
		}
		return fakeclaude.Plugin(at, args...)
	}}
	want := HandPlugin{}.Turned(true)
	ran, err := h.Apply(context.Background(), want)
	if err == nil || !strings.Contains(err.Error(), "install exited 1: no") || !slices.Equal(ran, []string{"claude plugin marketplace add " + handMarket}) {
		t.Fatalf("ran %q, %v", ran, err)
	}
	if s := handState(t, at); !s.Market.Present || s.Plugin.Present {
		t.Errorf("after the failure %+v", s)
	}
	fails = nil
	said = nil
	if ran, err = h.Apply(context.Background(), want); err != nil || !slices.Equal(said, []string{"install"}) || len(ran) != 1 {
		t.Errorf("the next try ran %q: %v", said, err)
	}

	// Its work is done, and it ends with an error all the same.
	h.Run = func(_ context.Context, args ...string) error {
		_ = fakeclaude.Plugin(at, args...)
		return errors.New("cut off")
	}
	if _, err := h.Apply(context.Background(), HandPlugin{}); err != nil || handState(t, at).Any() {
		t.Errorf("%+v %v", handState(t, at), err)
	}

	does = false
	h.Run = func(context.Context, ...string) error { return nil }
	if _, err := h.Apply(context.Background(), want); err == nil || !strings.Contains(err.Error(), "does not show") {
		t.Errorf("a command without an effect: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	h.Run = func(_ context.Context, args ...string) error { cancel(); return fakeclaude.Plugin(at, args...) }
	if ran, err := h.Apply(ctx, want); !errors.Is(err, context.Canceled) || len(ran) != 1 {
		t.Errorf("ended between two: %q %v", ran, err)
	}
}

func TestUserSettingsThatDoNotReadSayNothingOfThePlugin(t *testing.T) {
	t.Parallel()
	for _, holds := range []string{`{not json`, `[]`} {
		at := handFile(t, holds)
		if _, err := ReadHandPlugin(at); err == nil || !strings.Contains(err.Error(), at) {
			t.Errorf("%s: %v", holds, err)
		}
		h := HandPluginChange{UserSettings: at, Run: func(context.Context, ...string) error { t.Error("a command ran"); return nil }}
		if _, err := h.Apply(context.Background(), HandPlugin{}.Turned(true)); err == nil {
			t.Errorf("%s: applied", holds)
		}
	}
}
