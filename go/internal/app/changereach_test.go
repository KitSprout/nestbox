package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/changes/values"
	"nestbox/internal/claudeway"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/extensions"
	"nestbox/internal/inbox"
	"nestbox/internal/ipc"
	"nestbox/internal/launch"
	"nestbox/internal/layout"
	"nestbox/internal/online"
	"nestbox/internal/settings"
)

// declaredOnly is a module of the program of which only the declarations are there.
type declaredOnly struct{ core.Module }

func (declaredOnly) Start(core.Core) error { return nil }

// newReach is a warden with every settings key of the program and the modules that
// build the launch specs, change settings and judge a service online.
func newReach(t *testing.T, s *starts, host, folderKeys string, folders ...string) *starts {
	t.Helper()
	s.t, s.env, s.claude = t, []string{"PATH=/bin", "HOME=/home/you", "GH_TOKEN=x"}, "/c/claude"
	if s.none {
		s.claude = ""
	}
	own := []core.Module{s, launch.New(launch.WithLoginShell(func(context.Context, string) ([]string, error) { s.reads++; return s.env, nil })),
		online.New(online.WithProbe(func(context.Context, string) error { return nil })), extensions.New(),
		changes.New(changes.WithManagedDir(filepath.Join(t.TempDir(), "none")))}
	own = append(own, s.more...)
	mods := slices.Clone(own)
	for _, m := range modules() {
		if !slices.ContainsFunc(own, func(o core.Module) bool { return o.Name() == m.Name() }) {
			mods = append(mods, declaredOnly{m})
		}
	}
	s.Harness = coretest.New(t, coretest.Options{Folders: folders, WorkerTakes: s.takes, Before: func(lay layout.Layout) {
		text := "schema = 2\n"
		for _, f := range folders {
			text += "\n[[folder]]\nshort = \"" + f + "\"\npath = \"/p/" + f + "\"\n"
			if f == "web" {
				text += folderKeys
			}
		}
		writeText(t, lay.FolderSettings(), text)
		writeText(t, lay.HostSettings(), "schema = 2\n"+host)
		s.pinger(lay)
	}}, mods...)
	return s
}

// asked is a change of settings that the entry asks for, where nothing is changed
// before the yes.
func (s *starts) asked(kind string, content any) change.Proposed {
	s.t.Helper()
	raw, _ := json.Marshal(content)
	r := s.Tool("entry", "cse_e", coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: raw})
	if !r.OK {
		s.t.Fatalf("%s: %+v", raw, r.Error)
	}
	var p change.Proposed
	s.Decode(r, &p)
	return p
}

// when is what the text of a change says of when it takes effect.
func when(p change.Proposed) string {
	if _, row, ok := strings.Cut(p.Statement, "\nApplies "); ok {
		row, _, _ = strings.Cut(row, "\n")
		return strings.TrimSuffix(row, ".")
	}
	return "now" // the question of one line says it
}

// another is a value that the key takes and does not have, "" where there is none.
func (s *starts) another(k decl.Key) string {
	try := []string{"true", "false", "auto", "off", "on", "next_turn", "count", "once", `{at = "18:00"}`, "idle", "now", "folder", "data", "plan", "worktree", "newname", "05:15", "7", "3m", "7h", "900h", "/backups"}
	if text := values.Text(k, s.c.Settings(), "web"); strings.HasPrefix(text, "[") {
		try = []string{`["GH_TOKEN"]`, `["--verbose"]`, `[5]`, `["messages"]`, `[{from = "web", to = "docs"}]`, "[]"}
	}
	for _, v := range try {
		if text, err := settings.ParseTyped(k, v); err == nil && text != values.Text(k, s.c.Settings(), "web") {
			return v
		}
	}
	return ""
}

// The settings that restart a service are found by what the services start with. On a
// host where nothing stands over a value, each setting does what its mark in the
// reference says: that was once the list the restarts were made by.
func TestEverySettingRestartsWhatItsMarkSays(t *testing.T) {
	const bypass = "permission_mode = \"bypassPermissions\"\n"
	for name, host := range map[string]string{"plain": "", "taking lines without questions": "[entry]\n" + bypass} {
		folder := ""
		if host != "" {
			folder = bypass
		}
		s := newReach(t, &starts{}, host, folder, "docs", "web")
		looked := 0
		for _, d := range programDecls() {
			for _, k := range d.Keys() {
				switch k.Name() {
				case "rules.schema", "folder.short", "folder.path", "folder.state", "folder.expires":
					continue // no change of a setting
				case "plugin.by_hand":
					continue // Claude Code's commands write it, and no service starts by it
				}
				if k.Reserved() != "" {
					continue
				}
				v, of, web := s.another(k), "", k.Scope() == decl.Folder
				if v == "" {
					t.Fatalf("no value for %s", k.Name())
				}
				if web {
					of = "web"
				}
				want := map[decl.Effect]string{decl.Now: "now", decl.AtNextStart: "at each service's next start; no restart is arranged"}[k.Effect()]
				switch {
				case k.Effect() != decl.AtRestart:
				case web:
					want = "by restarting web when it is idle"
				case k.Scope() == decl.Entry:
					want = "by restarting entry when it is idle"
				default:
					want = "by restarting docs, entry and web, each when it is idle"
				}
				if got := when(s.asked(changes.KindSetting, map[string]any{"key": k.Name(), "folder": of, "value": v})); got != want {
					t.Errorf("%s: %s = %s applies %q, want %q", name, k.Name(), v, got, want)
				}
				looked++
			}
		}
		if looked < 80 {
			t.Errorf("%s: only %d settings were looked at", name, looked)
		}
	}
}

// Where a value stands over the one that is changed, or has the option left out, the
// services tell more than a mark does.
func TestAChangeNamesTheServicesThatStartOtherwiseAndNoOther(t *testing.T) {
	const none = "now; no service restarts for it"
	for _, c := range []struct {
		name, host, web, key, folder, value, want string
	}{
		{"a folder with a value of its own", "", "capacity = 3\n", "defaults.capacity", "", "7", "by restarting docs and entry, each when it is idle"},
		{"a session of its own, which the spawn mode gives anyway", "", "spawn = \"session\"\n", "folder.create_session", "web", "true", none},
		{"an option that the blacklist left out", "[blacklist]\nflags = [\"--verbose\"]\n", "service = { extra_flags = [\"--verbose\"] }\n", "blacklist.flags", "", "[]", "by restarting web when it is idle"},
		{"a blacklist that leaves nothing out", "", "", "blacklist.flags", "", `["--verbose"]`, "now"},
		{"a disabled folder", "", "", "folder.capacity", "off", "7", "at the next start of off"},
		{"a disabled folder among others", "", "", "defaults.capacity", "", "7", "by restarting docs, entry and web, each when it is idle, and at the next start of off"},
	} {
		folders := []string{"docs", "web"}
		if strings.HasPrefix(c.name, "a disabled") {
			folders = []string{"docs", "off", "web"}
		}
		s := newReach(t, &starts{}, c.host, c.web, folders...)
		if len(folders) == 3 {
			s.SetEnabled("off", false)
		}
		s.Settle()
		if got := when(s.asked(changes.KindSetting, map[string]any{"key": c.key, "folder": c.folder, "value": c.value})); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A folder that is given the value it has from the host already starts as before.
func TestAValueThatCountsAlreadyRestartsNothing(t *testing.T) {
	s := newReach(t, &starts{}, "[defaults]\ncapacity = 7\n", "", "docs", "web")
	p := s.asked(changes.KindMany, map[string]any{"changes": []map[string]any{{"key": "folder.capacity", "folder": "web", "value": "7"}, {"key": "folder.spawn", "folder": "docs", "value": "worktree"}}})
	for _, row := range []string{"folder.capacity of web: from 7 (default) to 7, now", "folder.spawn of docs: from unset to worktree, restarts docs when idle"} {
		if !strings.Contains(p.Statement, row) {
			t.Errorf("the statement lacks %q:\n%s", row, p.Statement)
		}
	}
	if got := s.yes(p); got != "2 settings were changed. docs restarts when it is idle." {
		t.Errorf("the answer: %q", got)
	}
	if n := len(s.c.Services().Waits(ipc.Folder("web"))); n > 0 {
		t.Errorf("%d actions wait for web", n)
	}
}

// Whether a service starts otherwise can hang on what is not known yet: then it is
// said so, and the service restarts only if it does. A setting that does not hang on
// it is told as ever.
func TestWhatCannotBeToldNowIsSaid(t *testing.T) {
	s := newReach(t, &starts{}, "", "", "web")
	s.unknown = true
	const why = "it is not known yet whether this Claude Code version can start without a session"
	for key, want := range map[string]string{"folder.capacity": "by restarting web when it is idle",
		"folder.create_session": "by restarting web when it is idle if that changes how it starts, which cannot be told now (" + why + ")"} {
		value := map[string]string{"folder.capacity": "7", "folder.create_session": "true"}[key]
		if got := when(s.asked(changes.KindSetting, map[string]any{"key": key, "folder": "web", "value": value})); got != want {
			t.Errorf("%s applies %q, want %q", key, got, want)
		}
	}
	p := s.asked(changes.KindMany, map[string]any{"changes": []map[string]any{{"key": "folder.create_session", "folder": "web", "value": "true"}, {"key": "usage.interval", "value": "20m"}}})
	for _, row := range []string{"folder.create_session of web: from false to true, may restart web when idle", "It cannot be told now whether web restarts: " + why} {
		if !strings.Contains(p.Statement, row) {
			t.Errorf("the statement lacks %q:\n%s", row, p.Statement)
		}
	}
}

// While no settings are in force nothing can be compared. The edit that puts the file
// right says so, and each service that then starts otherwise restarts.
func TestAnEditThatPutsTheSettingsInForceRestartsWhatStartsOtherwise(t *testing.T) {
	s := newReach(t, &starts{}, "[defaults]\ncapacity = 3\n", "capacity = 5\n", "docs", "web")
	pids := [2]int{s.Keeper.PID("docs"), s.Keeper.PID("web")}
	if err := os.Remove(filepath.Join(s.Layout.Confirmed(), "host.toml")); err != nil {
		t.Fatal(err)
	}
	writeText(t, s.Layout.HostSettings(), "schema = [")
	s.Restart()
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("docs"), false))
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	writeText(t, s.Layout.HostSettings(), "schema = 2\n[defaults]\ncapacity = 7\n")
	s.Advance(time.Minute)
	recs, _ := s.c.Changes().Records()
	if len(recs) != 1 {
		t.Fatalf("changes %+v", recs)
	}
	if said := "\nApplies by restarting entry when it is idle if that changes how it starts, which cannot be told now (no settings are in force).\n"; !strings.Contains(recs[0].Statement, said) {
		t.Errorf("the text lacks %q:\n%s", said, recs[0].Statement)
	}
	if r := s.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: recs[0].ID}); !r.OK {
		t.Fatalf("not confirmed: %+v", r.Error)
	}
	s.Settle()
	specs, _, _ := s.Keeper.State()
	if !slices.Contains(specs[ipc.Folder("docs")].Args, "7") || s.Keeper.PID("docs") == pids[0] || s.Keeper.PID("web") != pids[1] {
		t.Errorf("docs starts with %v; they run as %d and %d, were %v", specs[ipc.Folder("docs")].Args, s.Keeper.PID("docs"), s.Keeper.PID("web"), pids)
	}
}

// several are settings of the host that are changed together.
func several(pairs ...string) map[string]any {
	var out []map[string]any
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, map[string]any{"key": pairs[i], "value": pairs[i+1]})
	}
	return map[string]any{"changes": out}
}

// Settings changed together name the services of all of them, and those restart, no
// other; the ones for each service's next start add none.
func TestSettingsChangedTogetherRestartTheServicesTheyNameAndNoOther(t *testing.T) {
	s := newReach(t, &starts{}, "", "capacity = 3\nspawn = \"worktree\"\n", "docs", "web")
	idle := func() {
		for _, f := range []string{"docs", "entry", "web"} {
			s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), false))
		}
	}
	pids := func() (out [4]int) {
		for i, f := range []string{"docs", "entry", "web"} {
			out[i] = s.Keeper.PID(f)
		}
		out[3] = s.Keeper.PIDOf(pinger)
		return out
	}
	idle()
	s.Settle()
	was := pids()
	p := s.asked(changes.KindMany, several("env.exclude", `["GH_TOKEN"]`, "protect.files", "false", "host_name", "other", "usage.interval", "20m"))
	if strings.Contains(p.Statement, "restart") || !strings.Contains(p.Statement, "protect.files: from true to false, when a service next starts") {
		t.Errorf("settings for the next start: %s", p.Statement)
	}
	s.yes(p)
	s.Settle()
	if now := pids(); now != was {
		t.Errorf("settings for the next start restarted something: %v, were %v", now, was)
	}
	p = s.asked(changes.KindMany, several("defaults.capacity", "7", "defaults.spawn", "same-dir", "env.exclude", "[]", "usage.interval", "30m"))
	for _, row := range []string{"defaults.capacity: from unset to 7, restarts docs and entry when idle", "defaults.spawn: from unset to same-dir, restarts docs and entry when idle",
		"env.exclude: from [GH_TOKEN] to [], when a service next starts", "usage.interval: from 20m to 30m, now"} {
		if !strings.Contains(p.Statement, row) {
			t.Errorf("the statement lacks %q:\n%s", row, p.Statement)
		}
	}
	if got := s.yes(p); got != "4 settings were changed. docs and entry restart when they are idle." {
		t.Errorf("the answer: %q", got)
	}
	s.Settle()
	now := pids()
	if now[0] == was[0] || now[1] == was[1] || now[2] != was[2] || now[3] != was[3] {
		t.Errorf("docs, entry, web and the extension run as %v, were %v", now, was)
	}
}

// yes confirms a change in the entry and gives what is true then.
func (s *starts) yes(p change.Proposed) string {
	s.t.Helper()
	r := s.Confirm("cse_e", p.ID)
	if !r.OK {
		s.t.Fatalf("not confirmed: %+v", r.Error)
	}
	var st change.StateReply
	s.Decode(r, &st)
	return st.Outcome
}

// A service that no list of settings would name falls back as any other when it does
// not come online, to the settings that did it and to no other; the change says so.
func TestAServiceThatOnlyItsStartNamesFallsBack(t *testing.T) {
	s := newReach(t, &starts{}, "[blacklist]\nflags = [\"--verbose\"]\n", "service = { extra_flags = [\"--verbose\"] }\n", "web")
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	s.Settle()
	p := s.asked(changes.KindMany, several("blacklist.flags", "[]", "usage.interval", "20m"))
	s.yes(p)
	s.Settle()
	if specs, _, _ := s.Keeper.State(); !slices.Contains(specs[ipc.Folder("web")].Args, "--verbose") {
		t.Fatalf("web starts with %v", specs[ipc.Folder("web")].Args)
	}
	s.Advance(4 * time.Minute)
	specs, _, _ := s.Keeper.State()
	host, _ := os.ReadFile(s.Layout.HostSettings())
	if slices.Contains(specs[ipc.Folder("web")].Args, "--verbose") || !strings.Contains(string(host), `flags = ["--verbose"]`) || !strings.Contains(string(host), `interval = "20m"`) {
		t.Errorf("web starts with %v; the file:\n%s", specs[ipc.Folder("web")].Args, host)
	}
	r := s.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: p.ID})
	var st change.StateReply
	s.Decode(r, &st)
	if st.State != "applied" || st.Reason != change.ReasonFellBack || !strings.Contains(st.Outcome, "those of before are back") {
		t.Errorf("the change says %+v", st)
	}
}

// A hand edit that disables a folder and sets a start option of it restarts nothing,
// and says so.
func TestAnEditThatDisablesAFolderTooDoesNotRestartIt(t *testing.T) {
	s := newReach(t, &starts{}, "", "", "web")
	text, _ := os.ReadFile(s.Layout.FolderSettings())
	writeText(t, s.Layout.FolderSettings(), string(text)+"capacity = 7\nstate = \"disabled\"\n")
	s.Advance(time.Minute)
	recs, _ := s.c.Changes().Records()
	if len(recs) != 1 || !strings.Contains(recs[0].Statement, "Applies at the next start of web: capacity of web") {
		t.Errorf("changes %+v", recs)
	}
}

// Two settings that do something only together are both put back, and with --now the
// text says so; many at once are told apart in few rounds.
func TestSettingsThatWorkTogetherGoBackTogether(t *testing.T) {
	s := newReach(t, &starts{}, "", "spawn = \"session\"\n", "web")
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	s.Settle()
	if got := when(s.asked(changes.KindSetting, map[string]any{"key": "folder.capacity", "folder": "web", "value": "7", "now": true})); got != "now: web restarts at once" {
		t.Errorf("with now: %q", got)
	}
	s.yes(s.asked(changes.KindMany, map[string]any{"changes": []map[string]any{{"key": "folder.spawn", "folder": "web", "value": "worktree"},
		{"key": "folder.create_session", "folder": "web", "value": "true"}, {"key": "folder.peer_messages", "folder": "web", "value": "data"}}}))
	s.Advance(4 * time.Minute)
	text, _ := os.ReadFile(s.Layout.FolderSettings())
	if !strings.Contains(string(text), `spawn = "session"`) || strings.Contains(string(text), "create_session") || !strings.Contains(string(text), `peer_messages = "data"`) {
		t.Errorf("after the fall-back:\n%s", text)
	}
}

// A change that put a value back is not said to have gone with the ones it undid.
func TestAnUndoingThatStaysIsNotSaidToHaveGone(t *testing.T) {
	s := newReach(t, &starts{}, "", "", "web")
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	set := func(key, value string) change.Proposed {
		p := s.asked(changes.KindSetting, map[string]any{"key": key, "folder": "web", "value": value})
		s.yes(p)
		return p
	}
	capacity, spawn := set("folder.capacity", "7"), set("folder.spawn", "worktree")
	back := s.asked("change_revert", change.IDArgs{ID: capacity.ID})
	s.yes(back)
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	s.Advance(4 * time.Minute)
	recs, _ := s.c.Changes().Records()
	for _, r := range recs {
		if fell := r.Reason == change.ReasonFellBack; fell != (r.ID == spawn.ID) {
			t.Errorf("%s (%s) has the reason %q", r.ID, r.What, r.Reason)
		}
	}
}

// The mode a service starts in is the change's: undoing one that waits finds the
// service as it runs, though its file lets lines in by that mode.
func TestAModeUndoneBeforeTheRestartRestartsNothing(t *testing.T) {
	s := newReach(t, &starts{}, "defaults.deliver = [{way = \"automatic\"}]\n", "", "web")
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	s.Settle()
	p := s.asked(changes.KindSetting, map[string]any{"key": "folder.permission_mode", "folder": "web", "value": "bypassPermissions"})
	s.yes(p)
	if got := when(s.asked("change_revert", change.IDArgs{ID: p.ID})); got != "now; no service restarts for it" {
		t.Errorf("undoing it applies %q", got)
	}
}

// A service that never started has nothing to restart.
func TestAServiceThatHasNotStartedIsNotSaidToRestart(t *testing.T) {
	s := newReach(t, &starts{none: true}, "", "", "web")
	if got := when(s.asked(changes.KindSetting, map[string]any{"key": "folder.capacity", "folder": "web", "value": "7"})); got != "at the next start of web" {
		t.Errorf("it applies %q", got)
	}
}

// The start options of a disabled folder wait for its next start: nothing judges them
// meanwhile, and they stay.
func TestAStartOptionOfADisabledFolderStays(t *testing.T) {
	s := newReach(t, &starts{}, "", "", "web")
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	s.SetEnabled("web", false)
	s.Settle()
	s.yes(s.asked(changes.KindSetting, map[string]any{"key": "folder.capacity", "folder": "web", "value": "7"}))
	s.Advance(10 * time.Minute)
	if text, _ := os.ReadFile(s.Layout.FolderSettings()); !strings.Contains(string(text), "capacity = 7") || len(s.EventsOf("settings_rolled_back")) > 0 {
		t.Errorf("the option went:\n%s", text)
	}
	s.SetEnabled("web", true)
	s.Settle()
	if specs, _, _ := s.Keeper.State(); !slices.Contains(specs[ipc.Folder("web")].Args, "7") {
		t.Errorf("web starts with %v", specs[ipc.Folder("web")].Args)
	}
}

// A service that is held and has ended is not restarted either: it takes the option when
// it is let go.
func TestAStartOptionOfAHeldServiceWaitsForItsNextStart(t *testing.T) {
	s := newReach(t, &starts{}, "", "", "web")
	s.c.Services().Hold(ipc.Folder("web"), "a cause")
	s.Settle()
	set := map[string]any{"key": "folder.capacity", "folder": "web", "value": "7"}
	if got := when(s.asked(changes.KindSetting, set)); got != "by restarting web when it is idle" {
		t.Errorf("while it runs: %q", got)
	}
	s.Keeper.Exit("web", 0)
	s.Settle()
	if got := when(s.asked(changes.KindSetting, set)); got != "at the next start of web" {
		t.Errorf("once it has ended: %q", got)
	}
}

// A change that is undone before the service restarted for it restarts nothing, and says
// so.
func TestAChangeUndoneBeforeTheRestartRestartsNothing(t *testing.T) {
	s := newReach(t, &starts{}, "", "", "web")
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	s.Settle()
	pid := s.Keeper.PID("web")
	p := s.asked(changes.KindSetting, map[string]any{"key": "folder.capacity", "folder": "web", "value": "7"})
	s.yes(p)
	back := s.asked("change_revert", change.IDArgs{ID: p.ID})
	if got := when(back); got != "now; no service restarts for it" {
		t.Errorf("undoing it applies %q", got)
	}
	s.yes(back)
	if waits := s.c.Services().Waits(ipc.Folder("web")); len(waits) > 0 {
		t.Errorf("a restart waits still: %+v", waits)
	}
	s.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	s.Settle()
	if got := s.Keeper.PID("web"); got != pid {
		t.Errorf("web runs as %d, was %d", got, pid)
	}
}

// Asking what a change does writes no file, reads no login shell and tells the keeper
// nothing. What cannot be told yet is said; what does not hang on it is told.
func TestLookingWhatAChangeReachesTouchesNothing(t *testing.T) {
	s := &starts{shell: time.Hour}
	s = newReach(t, s, "", "", "web")
	files := func() string {
		out := ""
		_ = filepath.WalkDir(s.Layout.Data, func(p string, e os.DirEntry, _ error) error {
			if i, err := e.Info(); err == nil && !strings.Contains(p, "nestbox.db") && !e.IsDir() {
				out += p + " " + i.ModTime().String() + "\n"
			}
			return nil
		})
		return out
	}
	was, reads, sent := files(), s.reads, len(s.Keeper.Sent(ipc.TypeSetState))
	if got := when(s.asked(changes.KindSetting, map[string]any{"key": "folder.capacity", "folder": "web", "value": "7"})); got != "by restarting web when it is idle" && got != "at the next start of web" {
		t.Errorf("while the login shell is read: %q", got)
	}
	s.asked(changes.KindMany, several("defaults.capacity", "7", "protect.files", "false"))
	if now := files(); now != was || s.reads != reads || len(s.Keeper.Sent(ipc.TypeSetState)) != sent {
		t.Errorf("it touched something; reads %d, were %d; files:\n%s\nwere:\n%s", s.reads, reads, now, was)
	}
}

// What the ways of a notice need is looked at as it is after the change, whatever is in it,
// and what they cost is said before the yes.
func TestAWayOfANoticeStandsOnlyWithWhatItNeeds(t *testing.T) {
	s := newReach(t, &starts{more: []core.Module{claudeway.New(), inbox.New()}}, "[inbox.notice]\nway = \"automatic\"\nshow_in = \"entry/1\"\n", "", "docs", "web")
	set := func(key, value string) map[string]any {
		return map[string]any{"key": "inbox.notice." + key, "value": value}
	}
	out := func(key string) map[string]any { return map[string]any{"key": "inbox.notice." + key, "remove": true} }
	for name, c := range map[string]struct {
		changes []map[string]any
		says    string // "" where it can be made
	}{
		"both ways with a time":        {[]map[string]any{set("way", `["automatic", "scheduled"]`), set("timing", `{at = "18:00"}`)}, ""},
		"off, and its session out":     {[]map[string]any{set("way", "off"), out("show_in")}, ""},
		"without a time":               {[]map[string]any{set("way", "scheduled"), set("repeat", "once")}, "inbox.notice.way scheduled needs a time: set one with nestbox settings set inbox.notice.timing"},
		"its session out":              {[]map[string]any{set("way", `["next_turn", "automatic"]`), out("show_in")}, "inbox.notice.way automatic needs a session that tells you: none is there yet; once you have opened one, set its address, such as entry/1, as inbox.notice.show_in"},
		"its session out, by the time": {[]map[string]any{set("timing", `{at = "18:00"}`), out("show_in")}, "inbox.notice.way automatic needs a session that tells you: none is there yet; once you have opened one, set its address, such as entry/1, as inbox.notice.show_in"},
	} {
		raw, _ := json.Marshal(map[string]any{"changes": c.changes})
		r := s.Tool("entry", "cse_e", coredecl.ToolPropose, change.ProposeArgs{Kind: changes.KindMany, Content: raw})
		if r.OK != (c.says == "") || !r.OK && (!strings.Contains(r.Error.Message, c.says) || strings.Contains(r.Error.Message, "Inbox.")) {
			t.Errorf("%s: %+v", name, r.Error)
		}
	}
	if p := s.asked(changes.KindSetting, set("way", `["next_turn", "automatic"]`)); !strings.Contains(strings.Join(strings.Fields(p.Statement), " "), "each one spends usage and reads that session's whole context") {
		t.Errorf("the question does not name the cost: %s", p.Statement)
	}
	raw, _ := json.Marshal(out("show_in"))
	if r := s.Tool("entry", "cse_e", coredecl.ToolPropose, change.ProposeArgs{Kind: changes.KindSetting, Content: raw}); r.OK {
		t.Error("its session is taken out by itself")
	}
}
