package changes_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/changes"
	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/view"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/fakeclaude"
)

// pluginCommands stand in for the claude plugin commands.
type pluginCommands struct {
	mu  sync.Mutex
	ran []string
	// fails names the commands that do nothing and end with an error; after those that
	// do their work and end with one.
	fails, after []string
	// before, when set, is called before each command does its work.
	before func(args []string)
}

func (p *pluginCommands) option() changes.Option {
	return changes.WithClaude(func(c core.Core, exe string) (func(context.Context, ...string) error, error) {
		settings := c.Layout().UserSettings()
		if exe != c.Layout().ClaudeExe(unreadV) {
			return nil, errors.New("not the executable in use: " + exe)
		}
		return func(ctx context.Context, args ...string) error {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.ran = append(p.ran, strings.Join(args, " "))
			if p.before != nil {
				p.before(args)
			}
			if slices.Contains(p.fails, args[0]) {
				return errors.New("claude plugin " + args[0] + " exited 1: no")
			}
			err := fakeclaude.Plugin(settings, args...)
			if slices.Contains(p.after, args[0]) {
				return errors.New("claude plugin " + args[0] + ": cut off")
			}
			return err
		}, nil
	})
}

func (p *pluginCommands) taken() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.ran
	p.ran = nil
	return out
}

func (p *pluginCommands) failing(fails ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fails, p.after = fails, nil
}

func (w *world) handState() ccsettings.HandPlugin {
	w.T.Helper()
	s, err := ccsettings.ReadHandPlugin(w.Layout.UserSettings(), w.Layout.PluginMarket())
	if err != nil {
		w.T.Fatal(err)
	}
	return s
}

// userHolds writes the user settings, in which /mine stands for this install's marketplace.
func (w *world) userHolds(text string) {
	w.T.Helper()
	text = strings.ReplaceAll(text, `"/mine"`, strconv.Quote(w.Layout.PluginMarket()))
	if err := errors.Join(os.MkdirAll(filepath.Dir(w.Layout.UserSettings()), 0o700), os.WriteFile(w.Layout.UserSettings(), []byte(text), 0o600)); err != nil {
		w.T.Fatal(err)
	}
}

func (w *world) userSettings() (m map[string]any) {
	b, _ := os.ReadFile(w.Layout.UserSettings())
	_ = json.Unmarshal(b, &m)
	return m
}

// setByHand asks for the setting at a terminal, as the command does.
func (w *world) setByHand(value string) change.Proposed {
	w.T.Helper()
	return w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, stored.Setting{Key: "plugin.by_hand", Value: &value}))
}

// undone undoes a change at a terminal and gives the state of the undoing.
func (w *world) undone(id string) change.StateReply {
	w.T.Helper()
	p := w.revert(id)
	p.NeedsConfirm = false // it has the yes
	return w.carriedOut(p)
}

const (
	market = `"nestbox-local": {"source": {"source": "directory", "path": "/mine"}, "autoUpdate": true}`
	plugID = `"nestbox@nestbox-local"`
)

// The setting is a change like any other: stated with the file and the commands, asked
// about, recorded with what was there before and undone to just that, from each state;
// what else the user settings hold stays, and what holds already is refused.
func TestThePluginOfSessionsOpenedByHandIsASetting(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		holds  string
		on     bool
		turnOn []string
	}{
		"nothing":           {`{"model": "opus"}`, false, []string{"marketplace add", "install nestbox@nestbox-local"}},
		"no file":           {"", false, []string{"marketplace add", "install nestbox@nestbox-local"}},
		"known":             {`{"extraKnownMarketplaces": {` + market + `}}`, false, []string{"install nestbox@nestbox-local"}},
		"installed and off": {`{"extraKnownMarketplaces": {` + market + `}, "enabledPlugins": {` + plugID + `: false, "a@b": true}}`, false, []string{"enable nestbox@nestbox-local"}},
		"on":                {`{"extraKnownMarketplaces": {` + market + `}, "enabledPlugins": {"a@b": false, ` + plugID + `: true}}`, true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "")
			if c.holds != "" {
				w.userHolds(c.holds)
			}
			before := w.userSettings()
			if before == nil {
				before = map[string]any{}
			}
			value, was := "on", "off"
			if c.on {
				value, was = "off", "on"
			}
			// Off takes out what is left there, which has a test of its own.
			if left := name == "known" || name == "installed and off"; !left {
				if r := w.Call(coretest.Terminal(), true, changes.KindSetting, raw(`{"key":"plugin.by_hand","value":"`+was+`"}`)); r.OK || !strings.Contains(r.Error.Message, "plugin.by_hand is "+was+" already.") {
					t.Errorf("as it is: %+v", r)
				}
			}
			p := w.setByHand(value)
			if p.State != "pending" || !p.Ask || len(w.plugin.taken()) != 0 {
				t.Fatalf("%+v", p)
			}
			if value == "on" {
				rows := "\n\nValue now: off\nFile: " + w.Layout.UserSettings() + " (your Claude Code user settings)\nRuns: claude plugin " + c.turnOn[0]
				if !strings.HasPrefix(p.Statement, "Set plugin.by_hand to on: sessions you open yourself have nestbox's tools."+rows) || !strings.HasSuffix(p.Statement, "\nApplies to sessions opened from then on.") {
					t.Errorf("stated:\n%s", p.Statement)
				}
			}
			st := w.carriedOut(p)
			if st.State != "applied" || st.Outcome != "plugin.by_hand is "+value+"." || st.Old != `"`+was+`"` || st.New != `"`+value+`"` || w.handState().On() == c.on {
				t.Fatalf("%+v %+v", st, w.handState())
			}
			ran := w.plugin.taken()
			for i, want := range c.turnOn {
				if len(ran) != len(c.turnOn) || !strings.HasPrefix(ran[i], want) {
					t.Errorf("ran %q", ran)
				}
			}
			var l change.ListReply
			w.Decode(w.Call(coretest.Other(), false, coredecl.OpList, map[string]bool{"all": true}), &l)
			if len(l.Changes) != 1 || l.Changes[0].What != "plugin.by_hand: "+was+" -> "+value {
				t.Errorf("listed %+v", l.Changes)
			}
			back := w.undoInEntry(p.ID) // a session asks
			if back.State != "pending" {
				t.Fatalf("%+v", back)
			}
			w.confirmInEntry(back)
			w.Settle()
			if after := w.userSettings(); w.state(back.ID) != "applied" || !reflect.DeepEqual(after, before) {
				t.Errorf("undone %+v:\n%v\nwant\n%v", w.stored(back.ID), after, before)
			}
			// And the undoing undone, a second time through.
			if st := w.undone(back.ID); st.State != "applied" || w.handState().On() == c.on {
				t.Errorf("%+v %+v", st, w.handState())
			}
			if readFile(t, w.Layout.HostSettings()) != "" && strings.Contains(readFile(t, w.Layout.HostSettings()), "by_hand") {
				t.Error("nestbox's file holds it")
			}
		})
	}
}

// Taking the value out turns it off, and a value that it does not take, an item and an
// empty one are refused.
func TestThePluginSettingTakesItsTwoValuesAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	for content, says := range map[string]string{
		`{"key":"plugin.by_hand","value":"full"}`: `"full" is not one of ["on" "off"]`,
		`{"key":"plugin.by_hand","value":""}`:     "takes no empty value",
		`{"key":"plugin.by_hand","add":["on"]}`:   "list",
		`{"key":"plugin.by_hand","remove":true}`:  "has no value of its own to take out; it is off",
	} {
		if r := w.Call(coretest.Terminal(), true, changes.KindSetting, raw(content)); r.OK || !strings.Contains(r.Error.Message, says) {
			t.Errorf("%s: %+v", content, r.Error)
		}
	}
	w.carriedOut(w.setByHand("on"))
	p := w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, raw(`{"key":"plugin.by_hand","remove":true}`)))
	if st := w.carriedOut(p); st.State != "applied" || w.handState().Any() {
		t.Errorf("%+v", st)
	}
}

// The value is read from the user settings: what Claude Code's own /plugin turned off is
// off, for the query and the menu; settings that do not read give no value.
func TestThePluginSettingIsReadFromTheUserSettings(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	shown := func() (v view.NestboxValue) {
		for _, x := range w.show(coretest.Other(), view.ShowArgs{}).Nestbox {
			if x.Key == "plugin.by_hand" {
				v = x
			}
		}
		return v
	}
	for _, c := range []struct{ holds, value, level, own, from string }{
		{`{}`, "off", "", "", "default"},
		{`{"extraKnownMarketplaces": {` + market + `}, "enabledPlugins": {` + plugID + `: true}}`, "on", "user", `"on"`, ""},
		{`{"extraKnownMarketplaces": {` + market + `}, "enabledPlugins": {` + plugID + `: false}}`, "off", "user", "", "default"},
		{`{"enabledPlugins": {` + plugID + `: true}}`, "off", "user", "", "default"}, // from nowhere
	} {
		w.userHolds(c.holds)
		if v := shown(); v.Value != `"`+c.value+`"` || v.Level != c.level {
			t.Errorf("%s: %+v", c.holds, v)
		}
		if s := settingIn(t, w.menu(), "", "plugin.by_hand"); s.Value != c.value || s.Own != c.own || s.From != c.from || s.Group != "" || s.Form != "switch" ||
			!slices.Equal(s.Choices, []string{"off", "on"}) || s.Fixed != "" {
			t.Errorf("%s: in the menu %+v", c.holds, s)
		}
	}
	writeFile(t, w.Layout.UserSettings(), `{"model": `)
	s := w.show(coretest.Terminal(), view.ShowArgs{})
	if text := renderSettings(t, s); !strings.Contains(text, "plugin.by_hand  = unknown\n") || len(s.Warnings) != 1 || !strings.Contains(s.Warnings[0], "settings.json cannot be read") {
		t.Errorf("%q\n%s", s.Warnings, text)
	}
	if m := settingIn(t, w.menu(), "", "plugin.by_hand"); !strings.Contains(m.Fixed, "cannot be read") || m.Value != "" {
		t.Errorf("in the menu %+v", m)
	}
	if r := w.Call(coretest.Terminal(), true, changes.KindSetting, raw(`{"key":"plugin.by_hand","value":"on"}`)); r.OK || !strings.Contains(r.Error.Message, "Nothing was changed.") {
		t.Errorf("changed all the same: %+v", r)
	}
}

// The setting has no place in nestbox's files: an edit that writes it there is refused
// with the command, and what was in force stays.
func TestThePluginSettingInAFileIsRefusedWithTheCommandThatSetsIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "schema = 2\nusage.interval = \"20m\"\n")
	writeFile(t, w.Layout.HostSettings(), "schema = 2\nusage.interval = \"30m\"\n\n[plugin]\nby_hand = \"on\"\n")
	w.Advance(6 * time.Second)
	evs := w.EventsOf("config_invalid")
	if len(evs) != 1 || !strings.Contains(evs[0].Fields["problems"], "plugin.by_hand: is not kept in this file") || !strings.Contains(evs[0].Fields["problems"], "nestbox settings set plugin.by_hand <value>") {
		t.Fatalf("%+v", evs)
	}
	if keyInterval.Get(w.o.c.Settings()) != 20*time.Minute || w.handState().Any() || len(w.plugin.taken()) != 0 {
		t.Error("the edit was taken up")
	}
}

// Among several settings it is one part: after Claude Code's files and before nestbox's
// own, with one yes, and undone with the others to what was there.
func TestThePluginSettingAmongSeveral(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.plugin.before = func([]string) {
		if !strings.Contains(readFile(t, w.local()), "opus") || strings.Contains(readFile(t, w.Layout.HostSettings()), "20m") {
			t.Error("not after Claude Code's files and before nestbox's own")
		}
	}
	content := raw(`{"changes":[{"key":"usage.interval","value":"20m","old":""},{"key":"plugin.by_hand","value":"\"on\"","old":""},{"folder":"web","key_path":"model","value":"opus"}]}`)
	r := w.Call(coretest.Terminal(), true, changes.KindMany, content)
	var p changes.SaveReply
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	w.Decode(r, &p)
	if !p.NeedsConfirm || !slices.Contains(p.Rows, stored.Row{Key: "plugin.by_hand", Old: "off", New: "on", When: "in sessions opened from then on"}) ||
		!strings.Contains(p.Statement, "\nRuns: claude plugin marketplace add ") || !strings.Contains(p.Statement, "plugin.by_hand to on") {
		t.Fatalf("%+v", p)
	}
	if st := w.carriedOut(p.Proposed); st.State != "applied" || !w.handState().On() || keyInterval.Get(w.o.c.Settings()) != 20*time.Minute {
		t.Fatalf("%+v", st)
	}
	w.plugin.before = nil
	if st := w.undone(p.ID); st.State != "applied" || len(w.userSettings()) != 0 || keyInterval.Get(w.o.c.Settings()) != 10*time.Minute || strings.Contains(readFile(t, w.local()), "opus") {
		t.Errorf("undone: %+v %v", st, w.userSettings())
	}
	// It alone, as the menu saves it, and as it is already.
	r = w.Call(coretest.Terminal(), true, changes.KindMany, raw(`{"changes":[{"key":"plugin.by_hand","value":"\"on\"","old":""}]}`))
	w.Decode(r, &p)
	if st := w.carriedOut(p.Proposed); st.State != "applied" || st.Outcome != "plugin.by_hand is on." || st.Old != `"off"` || st.New != `"on"` {
		t.Errorf("%+v", st)
	}
	if r := w.Call(coretest.Terminal(), true, changes.KindMany, raw(`{"changes":[{"key":"plugin.by_hand","value":"on"}]}`)); r.OK || !strings.Contains(r.Error.Message, "Nothing would change") {
		t.Errorf("%+v", r)
	}
	if r := w.Call(coretest.Terminal(), true, changes.KindMany, raw(`{"changes":[{"key":"plugin.by_hand","value":"off","old":""}]}`)); r.OK || r.Error.Code != "changed_since" {
		t.Errorf("another value than the one seen: %+v", r)
	}
}

// A command that fails after the first leaves the change under way: it says why, is
// tried again and goes on from there, over a restart of the warden too, and undoing it
// gives back what was there before the first.
func TestAPluginChangeThatFailsPartwayGoesOnFromThere(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{changes.KindSetting, changes.KindMany} {
		for _, restart := range []bool{false, true} {
			w := newWorld(t, "")
			writeFile(t, w.Layout.UserSettings(), `{"model": "opus"}`)
			w.plugin.failing("install")
			content := raw(`{"key":"plugin.by_hand","value":"on"}`)
			if kind == changes.KindMany {
				content = raw(`{"changes":[{"key":"plugin.by_hand","value":"on"},{"key":"usage.interval","value":"20m"}]}`)
			}
			p := w.proposed(w.Call(coretest.Terminal(), true, kind, content))
			st := w.carriedOut(p)
			if st.State != "applying" || !strings.Contains(st.Reason, "install exited 1: no") {
				t.Errorf("%s: %+v", kind, st)
			}
			if s := w.handState(); !s.Market.Present || s.On() {
				t.Errorf("%s: %+v", kind, s)
			}
			if ran := w.plugin.taken(); len(ran) != 2 {
				t.Errorf("%s: ran %q", kind, ran)
			}
			w.plugin.failing()
			if restart {
				w.Restart()
			}
			w.Advance(time.Hour)
			if w.state(p.ID) != "applied" || !w.handState().On() {
				t.Fatalf("%s, restart %v: %+v", kind, restart, w.stored(p.ID))
			}
			if ran := w.plugin.taken(); !slices.Equal(ran, []string{"install nestbox@nestbox-local"}) {
				t.Errorf("%s, restart %v: ran %q", kind, restart, ran)
			}
			if st := w.undone(p.ID); st.State != "applied" || !reflect.DeepEqual(w.userSettings(), map[string]any{"model": "opus"}) {
				t.Errorf("%s, restart %v, undone: %+v %v", kind, restart, st, w.userSettings())
			}
		}
	}
}

// A warden that ended while a command ran finds its work done, and what was there before
// it is still what an undoing gives back.
func TestAPluginCommandThatEndedWithTheWardenIsNotRunAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.setByHand("on")
	w.plugin.after = []string{"install"}
	st := w.carriedOut(p) // it did its work, though it ended with an error
	if st.State != "applied" || !w.handState().On() {
		t.Fatalf("%+v", st)
	}
	if back := w.undone(p.ID); back.State != "applied" || w.handState().Any() || w.handState().Markets {
		t.Errorf("%+v %+v", back, w.handState())
	}
}

// One that keeps failing opens the event, and ending it says what was done and leaves
// that where it is.
func TestAPluginChangeThatStallsIsEndedWithItsStepsNamed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.plugin.failing("install")
	p := w.setByHand("on")
	w.carriedOut(p)
	w.Advance(3 * time.Hour)
	if len(w.EventsOf("change_apply_stalled")) != 1 {
		t.Fatalf("%+v", w.stored(p.ID))
	}
	st := w.reject(p.ID)
	if !st.Stopped || st.Steps != "ran claude plugin marketplace add "+w.Layout.PluginMarket() || !w.handState().Market.Present {
		t.Errorf("%+v", st)
	}
	w.plugin.failing()
	if st := w.carriedOut(w.setByHand("on")); st.State != "applied" {
		t.Errorf("%+v", st)
	}
}

// Without a Claude Code in use, with one that lacks the commands, and beside user
// settings that stopped reading, nothing is run and the reason is said.
//
//gate:slow it makes a warden of its own for each reason
func TestAPluginChangeThatCannotBeMadeSaysWhy(t *testing.T) {
	t.Parallel()
	ask := raw(`{"key":"plugin.by_hand","value":"on"}`)
	w := newWorldWith(t, "", &others{noClaude: true})
	if r := w.Call(coretest.Terminal(), true, changes.KindSetting, ask); r.OK || r.Error.Code != "no_claude" {
		t.Errorf("no Claude Code: %+v", r)
	}

	w = newWorld(t, "[blacklist]\nsettings = [\"enabledPlugins\"]\n")
	if r := w.Call(coretest.Terminal(), true, changes.KindSetting, ask); r.OK || r.Error.Code != "blacklisted" {
		t.Errorf("a key that nestbox never writes: %+v", r)
	}

	w = newWorldWith(t, "", &others{lacks: "plugin_by_hand"})
	w.o.c.Publish(facts.SetClaudeInUse("2.1.400"))
	w.Settle()
	if r := w.Call(coretest.Terminal(), true, changes.KindSetting, ask); r.OK || !strings.Contains(r.Error.Message, "Claude Code 2.1.400 lacks the commands that add a plugin") {
		t.Errorf("without the commands: %+v", r)
	}

	w = newWorld(t, "")
	p := w.setByHand("on")
	writeFile(t, w.Layout.UserSettings(), `{broken`)
	if st := w.carriedOut(p); st.State != "failed" || !strings.Contains(st.Reason, "cannot be read") || len(w.plugin.taken()) != 0 {
		t.Errorf("before the first command: %+v", st)
	}

	w = newWorld(t, "")
	w.plugin.failing("install")
	p = w.setByHand("on")
	w.carriedOut(p)
	good := readFile(t, w.Layout.UserSettings())
	w.plugin.failing()
	writeFile(t, w.Layout.UserSettings(), `{broken`)
	w.Advance(10 * time.Minute)
	if r := w.stored(p.ID); r.State != "applying" || !strings.Contains(r.Reason, "cannot be read") {
		t.Errorf("between two: %+v", r)
	}
	writeFile(t, w.Layout.UserSettings(), good)
	w.Advance(3 * time.Hour)
	if w.state(p.ID) != "applied" || !w.handState().On() {
		t.Errorf("put right: %+v", w.stored(p.ID))
	}
}

// In the entry it is proposed as any setting; a folder's session has no changes_propose.
func TestThePluginSettingIsAskedForInTheEntry(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.propose(w.entry(), changes.KindSetting, raw(`{"key":"plugin.by_hand","value":"on"}`)))
	if p.State != "pending" {
		t.Fatalf("%+v", p)
	}
	w.confirmInEntry(p)
	w.Settle()
	if w.state(p.ID) != "applied" || !w.handState().On() {
		t.Errorf("%+v", w.stored(p.ID))
	}
	if r := w.propose(w.entry(), changes.KindSetting, raw(`{"key":"plugin.by_hand","value":"off","back":{}}`)); r.OK || !strings.Contains(r.Error.Message, `no field "back"`) {
		t.Errorf("a field of nestbox's own: %+v", r)
	}
}

// Turning it off goes on from the failed command too, though the value reads off once the
// first is through: nothing of it stays in the user's settings.
func TestAPluginTurnedOffInPartIsTurnedOffWhole(t *testing.T) {
	t.Parallel()
	const on = `{"extraKnownMarketplaces": {` + market + `}, "enabledPlugins": {` + plugID + `: true}}`
	for kind, content := range map[string]string{
		changes.KindSetting: `{"key":"plugin.by_hand","value":"off"}`,
		changes.KindMany:    `{"changes":[{"key":"plugin.by_hand","value":"off"},{"key":"usage.interval","value":"20m"}]}`,
	} {
		w := newWorld(t, "")
		w.userHolds(on)
		before := w.userSettings()
		w.plugin.failing("marketplace")
		p := w.proposed(w.Call(coretest.Terminal(), true, kind, raw(content)))
		if st := w.carriedOut(p); st.State != "applying" || w.handState().On() || !w.handState().Market.Present {
			t.Errorf("%s: %+v", kind, st)
		}
		w.plugin.failing()
		w.Restart()
		w.Advance(time.Hour)
		if w.state(p.ID) != "applied" || w.handState().Any() || keyInterval.Get(w.o.c.Settings()) == 20*time.Minute != (kind == changes.KindMany) {
			t.Errorf("%s: %+v %+v", kind, w.stored(p.ID), w.handState())
		}
		if d := w.stored(p.ID).Details; kind == changes.KindMany && (strings.Count(d, `"key":"plugin.by_hand"`) != 1 || !strings.Contains(d, `"old":"on","new":"off"`)) {
			t.Errorf("recorded %s", d)
		}
		if st := w.undone(p.ID); st.State != "applied" || !reflect.DeepEqual(w.userSettings(), before) {
			t.Errorf("%s, undone: %+v\n%v", kind, st, w.userSettings())
		}
	}
}

// A key that the user keeps nestbox from writing after the change was asked for is not
// written by it.
func TestAPluginChangeThatWaitsIsHeldAgainstTheBlacklistAsItIsThen(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.setByHand("on")
	w.carriedOut(w.proposed(w.Call(coretest.Terminal(), true, changes.KindSetting, raw(`{"key":"blacklist.settings","add":["enabledPlugins"]}`))))
	if st := w.carriedOut(p); st.State != "failed" || !strings.Contains(st.Reason, "blacklist.settings") || len(w.plugin.taken()) != 0 {
		t.Errorf("%+v", st)
	}
}

// Off takes out what is left of the plugin where the value is off already, says so, and
// its undoing gives that back; on from there, and the value to be taken out, as ever.
func TestTurningThePluginOffTakesOutWhatIsLeftOfIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		holds string
		runs  []string
	}{
		"the marketplace alone": {`{"model": "opus", "extraKnownMarketplaces": {` + market + `}}`, []string{"marketplace remove nestbox-local"}},
		"the plugin, off": {`{"extraKnownMarketplaces": {` + market + `}, "enabledPlugins": {` + plugID + `: false}}`,
			[]string{"uninstall nestbox@nestbox-local", "marketplace remove nestbox-local"}},
		"the plugin alone": {`{"enabledPlugins": {` + plugID + `: true, "a@b": true}}`, []string{"uninstall nestbox@nestbox-local"}},
	} {
		for kind, content := range map[string]string{
			`{"key":"plugin.by_hand","value":"off"}`:                                                      changes.KindSetting,
			`{"key":"plugin.by_hand","remove":true}`:                                                      changes.KindSetting,
			`{"changes":[{"key":"plugin.by_hand","value":"off"},{"key":"usage.interval","value":"20m"}]}`: changes.KindMany,
		} {
			kind, content = content, kind
			w := newWorld(t, "")
			w.userHolds(c.holds)
			before := w.userSettings()
			p := w.proposed(w.Call(coretest.Terminal(), true, kind, raw(content)))
			says := "Take what is left of nestbox's plugin out of your Claude Code user settings; plugin.by_hand stays off.\n"
			if kind == changes.KindMany {
				says = "\nplugin.by_hand: from off (some of the plugin is left) to off, in sessions opened from then on\n"
			}
			if !p.NeedsConfirm || !strings.Contains(p.Statement, says) {
				t.Errorf("%s: %s", name, p.Statement)
			}
			if st := w.carriedOut(p); st.State != "applied" || w.handState().Any() || !slices.Equal(w.plugin.taken(), c.runs) {
				t.Errorf("%s: %+v %+v", name, st, w.handState())
			}
			if r := w.Call(coretest.Terminal(), true, changes.KindSetting, raw(`{"key":"plugin.by_hand","value":"off"}`)); r.OK || !strings.Contains(r.Error.Message, "is off already") {
				t.Errorf("%s: nothing is left, and %+v", name, r)
			}
			if st := w.undone(p.ID); st.State != "applied" || !reflect.DeepEqual(w.userSettings(), before) {
				t.Errorf("%s, undone: %+v\n%v\nwant\n%v", name, st, w.userSettings(), before)
			}
			on := w.setByHand("on")
			if st := w.carriedOut(on); st.State != "applied" || !w.handState().On() {
				t.Errorf("%s, on: %+v", name, st)
			}
			if st := w.undone(on.ID); st.State != "applied" || !reflect.DeepEqual(w.userSettings(), before) {
				t.Errorf("%s, on and undone: %+v\n%v", name, st, w.userSettings())
			}
		}
	}
}

// Two installs of one user have one name for the marketplace. What leads to another's
// folder is off for this one and not taken out by it; on replaces it, says so before the
// yes, and its undoing leads back there.
func TestThePluginOfAnotherInstallIsReplacedKnowinglyAndGivenBack(t *testing.T) {
	t.Parallel()
	const other = `{"model": "opus", "extraKnownMarketplaces": {"nestbox-local": {"source": {"source": "directory", "path": "/work/other/nestbox/plugin-market"}, "autoUpdate": true}}, "enabledPlugins": {` + plugID + `: %s}}`
	for _, c := range []struct {
		theirs string
		runs   []string
	}{{"true", []string{"marketplace add"}}, {"false", []string{"marketplace add", "enable"}}} {
		for _, kind := range []string{changes.KindSetting, changes.KindMany} {
			w := newWorld(t, "")
			w.userHolds(fmt.Sprintf(other, c.theirs))
			before := w.userSettings()
			for _, x := range w.show(coretest.Other(), view.ShowArgs{}).Nestbox {
				if x.Key == "plugin.by_hand" && (x.Value != `"off"` || x.Set) {
					t.Errorf("shown as %+v", x)
				}
			}
			if s := settingIn(t, w.menu(), "", "plugin.by_hand"); s.Value != "off" || s.Own != "" {
				t.Errorf("in the menu %+v", s)
			}
			r := w.Call(coretest.Terminal(), true, changes.KindSetting, raw(`{"key":"plugin.by_hand","value":"off"}`))
			if want := "plugin.by_hand is off already. The marketplace nestbox-local in your Claude Code user settings leads to another nestbox " +
				"(/work/other/nestbox/plugin-market) and stays."; r.OK || !strings.Contains(r.Error.Message, want) {
				t.Errorf("off: %+v", r.Error)
			}
			content := `{"key":"plugin.by_hand","value":"on"}`
			if kind == changes.KindMany {
				content = `{"changes":[{"key":"plugin.by_hand","value":"on"},{"key":"usage.interval","value":"20m"}]}`
			}
			p := w.proposed(w.Call(coretest.Terminal(), true, kind, raw(content)))
			lose := map[string]string{"true": "; sessions you open yourself lose that one's tools"}[c.theirs]
			if !strings.Contains(p.Statement, "\nReplaces: the marketplace nestbox-local, which leads to another nestbox now (/work/other/nestbox/plugin-market)"+
				lose+"\nRuns: claude plugin marketplace add "+w.Layout.PluginMarket()) {
				t.Errorf("stated:\n%s", p.Statement)
			}
			if st := w.carriedOut(p); st.State != "applied" || !w.handState().On() {
				t.Fatalf("%+v %+v", st, w.handState())
			}
			ran := w.plugin.taken()
			for i, want := range c.runs {
				if len(ran) != len(c.runs) || !strings.HasPrefix(ran[i], want) {
					t.Errorf("ran %q", ran)
				}
			}
			back := w.revert(p.ID)
			if !strings.Contains(back.Statement, "\nLeads back: the marketplace nestbox-local to the other nestbox (/work/other/nestbox/plugin-market)\n") {
				t.Errorf("the undoing is stated:\n%s", back.Statement)
			}
			if kind == changes.KindSetting && !strings.Contains(back.Statement, "nestbox's plugin in your Claude Code user settings is the other nestbox's again") {
				t.Errorf("the undoing is stated:\n%s", back.Statement)
			}
			back.NeedsConfirm = false
			if st := w.carriedOut(back); st.State != "applied" || !reflect.DeepEqual(w.userSettings(), before) {
				t.Errorf("undone %+v\n%v\nwant\n%v", st, w.userSettings(), before)
			}
		}
	}
}
