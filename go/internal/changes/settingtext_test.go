package changes_test

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

func TestASettingFromASessionIsStatedWithItsOldAndNewValueTargetAndTiming(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.propose(w.entry(), changes.KindSetting, map[string]string{"key": "update.claude", "value": "off"}))
	if p.Statement != "Set update.claude from auto to off for the host now." {
		t.Errorf("statement %q", p.Statement)
	}
	rec := w.record(p.ID)
	if rec.What != "update.claude: auto -> off" || rec.Source != "the entry's session" {
		t.Errorf("what %q, source %q", rec.What, rec.Source)
	}
}

func TestAListSettingOfAFolderNamesTheFolderAndTheItemAdded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]string{"key": "folder.service.extra_flags", "value": `["--beta"]`, "folder": "web"}))
	if rec := w.record(p.ID); rec.What != "folder.service.extra_flags: add --beta" || rec.Folder != "web" {
		t.Errorf("what %q", rec.What)
	}
	st := w.confirmInEntry(p)
	if st.Outcome != "folder.service.extra_flags is [--beta] for web." {
		t.Errorf("outcome %q", st.Outcome)
	}
}

func TestASettingSetAtTheTerminalIsAQuestionOfOneLineAndItsResultSaysTheNewValue(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.propose(coretest.Terminal(), changes.KindSetting, map[string]string{"key": "blacklist.flags", "value": `["--beta"]`}))
	if p.Statement != "Set blacklist.flags to [--beta] now (currently [])?" {
		t.Errorf("statement %q", p.Statement)
	}
	if st := w.confirmByCode(p); st.Outcome != "blacklist.flags is [--beta]." {
		t.Errorf("outcome %q", st.Outcome)
	}
	a := w.proposed(w.Call(coretest.Terminal(), true, changes.OpSet, changes.SetArgs{Key: "usage.interval", Value: "1d"}))
	if !a.AppliedAtOnce || a.Outcome != "usage.interval is 1d." {
		t.Errorf("applied at once: %+v", a)
	}
	var list struct {
		Changes []struct{ What string } `json:"changes"`
	}
	w.Decode(w.Call(coretest.Other(), false, coredecl.OpList, map[string]bool{"all": true}), &list)
	if len(list.Changes) == 0 || list.Changes[0].What != "usage.interval: 10m -> 1d" {
		t.Errorf("list %+v", list.Changes)
	}
	_ = core.EntryFolder
}

// A rejected setting's result says the setting is unchanged, without the
// change's id.
func TestARejectedSettingsResultSaysTheSettingIsUnchanged(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.proposed(w.propose(w.entry(), changes.KindSetting, map[string]string{"key": "blacklist.flags", "value": `["--beta"]`}))
	var st change.StateReply
	w.Decode(w.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: p.ID}), &st)
	if st.State != "rejected" || st.Outcome != "Rejected; blacklist.flags is unchanged." {
		t.Errorf("%s: %q", st.State, st.Outcome)
	}
}

func TestTheAnswerToAChangedSettingEndsWithWhatItsModuleSaysOfIt(t *testing.T) {
	w := newWorld(t, "")
	w.o.says = func(key, folder string) string {
		if got := keyInterval.Get(w.o.c.Settings()); key == "usage.interval" && got != 24*time.Hour {
			t.Errorf("asked before the change is in effect: %v", got)
		}
		return map[string]string{"usage.interval": "Read once a day.", "folder.peer_messages web": "Its messages are data."}[strings.TrimSpace(key+" "+folder)]
	}
	a := w.proposed(w.Call(coretest.Terminal(), true, changes.OpSet, changes.SetArgs{Key: "usage.interval", Value: "1d"}))
	if a.Outcome != "usage.interval is 1d. Read once a day." {
		t.Errorf("one setting: %q", a.Outcome)
	}
}

func TestTheModulesAreAskedOfTheEntrysSettingWhenTheEntryIsNamedAsAFolder(t *testing.T) {
	w := newWorld(t, "")
	w.o.says = func(key, folder string) string { return "Asked of " + strings.TrimSpace(key+" "+folder) + "." }
	a := w.proposed(w.Call(coretest.Terminal(), true, changes.OpSet, changes.SetArgs{Key: "folder.peer_messages", Folder: core.EntryFolder, Value: "off"}))
	if !a.AppliedAtOnce {
		a.Outcome = w.confirmByCode(a).Outcome
	}
	if !strings.HasSuffix(a.Outcome, "Asked of entry.peer_messages.") {
		t.Errorf("outcome %q", a.Outcome)
	}
}

func TestWhatTheModulesSayOfSeveralSettingsNamesTheFolders(t *testing.T) {
	w := newWorld(t, "")
	w.o.says = func(key, folder string) string {
		return map[string]string{"usage.interval": "Read often.", "folder.peer_messages web": "Its messages are data.",
			"entry.peer_messages": "Its messages are data."}[strings.TrimSpace(key+" "+folder)]
	}
	r, p := w.save(changes.SaveArgs{Keys: []changes.KeyEdit{{Key: "usage.interval", Value: "20m", Old: was("")},
		{Key: "folder.peer_messages", Folder: "web", Value: "off", Old: was("")},
		{Key: "entry.peer_messages", Value: "off", Old: was("")}}})
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	want := "3 settings were changed. usage.interval: Read often. entry, web: Its messages are data."
	if st := w.carriedOut(p.Proposed); st.Outcome != want {
		t.Errorf("outcome %q, want %q", st.Outcome, want)
	}
}
