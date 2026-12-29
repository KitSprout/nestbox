package changes_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

func (w *world) holdLocal(text string) {
	w.T.Helper()
	if err := os.MkdirAll(filepath.Dir(w.local()), 0o700); err != nil {
		w.T.Fatal(err)
	}
	if err := os.WriteFile(w.local(), []byte(text), 0o600); err != nil {
		w.T.Fatal(err)
	}
}

func summary(p change.Proposed) string {
	s, _ := confirm.Split(p.Statement)
	return s
}

// The summary is all that a question shows for sure: a rule of everything is named in
// it however many there are, and so is what a list or a group loses.
func TestTheSummaryNamesWhatIsWideAndWhatGoes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	w.holdLocal(`{"permissions":{"deny":["Bash(rm:*)"]}}`)
	const five = `["Bash(npm run build:*)","Bash(npm run lint:*)","Bash(npm run test:*)","Bash(git status:*)","Bash(*)"]`
	for _, c := range []struct{ kind, content, want string }{
		{changes.KindClaudeSetting, `{"folder":"web","key_path":"permissions.allow","add":` + five + `}`,
			"Allow 5 commands without asking in the folder web: every command, npm run build, npm run lint, npm run test and 1 more."},
		{changes.KindClaudeSetting, `{"folder":"web","key_path":"permissions.allow","add":["WebFetch(domain:docs.example.com)","WebFetch(domain:b.example.com)","Edit(//**)","Bash"]}`,
			"Allow 4 tool uses without asking in the folder web: Edit(//**), every command and 2 more."},
		{changes.KindClaudeSetting, `{"folder":"web","key_path":"permissions.additionalDirectories","add":["/work/some/long/path/for/a/project","/work/some/other/long/path","/"]}`,
			"Add 3 items to permissions.additionalDirectories in the folder web: /, /work/some/long/path/for/a/project and 1 more."},
		{changes.KindClaudeSetting, `{"folder":"web","key_path":"permissions.deny","value":["Read"]}`,
			"Set the deny list in the folder web to 1 tool use: Read, dropping 1 command (rm)."},
		{changes.KindClaudeSetting, `{"folder":"web","key_path":"permissions","value":{"allow":["Bash(*)"],"defaultMode":"acceptEdits"}}`,
			"Set permissions in the folder web to 2 values: allow every command, defaultMode acceptEdits, removing deny."},
		{changes.KindMany, `{"changes":[{"key":"defaults.messaging.scope","value":"folder"},{"key":"usage.interval","value":"30m"},{"folder":"web","key_path":"permissions.allow","add":` + five + `}]}`,
			"Change 3 settings: defaults.messaging.scope to folder for every folder without its own, permissions.allow of web adds 5 commands (every command, npm run build, npm run lint, npm run test and 1 more) and 1 more."},
	} {
		if got := summary(w.byCommand(c.kind, raw(c.content))); got != c.want {
			t.Errorf("%s\nwant\n%s", got, c.want)
		}
	}
}

// What a text leaves out, since it is so already, is not written later either.
func TestAValueThatIsThereAlreadyIsNoPartOfTheChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[usage]\ninterval = \"20m\"\n")
	w.holdLocal(`{"model":"opus"}`)
	p := w.proposed(w.propose(w.entry(), changes.KindMany, raw(`{"changes":[{"key":"usage.interval","value":"20m"},{"folder":"web","key_path":"model","value":"opus"},{"key":"defaults.messaging.scope","value":"folder"}]}`)))
	if got := w.stored(p.ID).Content; got != `{"changes":[{"key":"defaults.messaging.scope","value":"folder","old":""}]}` ||
		!strings.Contains(p.Statement, "\nLeft out, as nothing changes: usage.interval\nLeft out, as nothing changes: model of web") {
		t.Errorf("%s\n%s", got, p.Statement)
	}
	w.byCommand(changes.KindSetting, setArgs{Key: "usage.interval", Value: "45m"})
	w.holdLocal(`{"model":"haiku"}`)
	w.confirmInEntry(p)
	w.Settle()
	if got := keyInterval.Get(w.o.c.Settings()); got.Minutes() != 45 || !strings.Contains(readFile(t, w.local()), "haiku") {
		t.Errorf("%s; %s", got, readFile(t, w.local()))
	}
}

// The warden ended between the write and its record: the next one finds the item
// there, and the change can still be undone.
func TestAnItemWrittenBeforeARestartCanStillBeUndone(t *testing.T) {
	t.Parallel()
	for kind, content := range map[string]string{
		changes.KindSetting: `{"key":"blacklist.flags","add":"--b"}`,
		changes.KindMany:    `{"changes":[{"key":"blacklist.flags","add":"--b"},{"folder":"web","key_path":"permissions.allow","add":"Read"}]}`,
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "[blacklist]\nflags = [\"--a\"]\n")
			p := w.byCommand(kind, raw(content))
			w.confirmByCode(p)
			w.Settle()
			if err := w.o.c.Tx(func(tx *store.Tx) error {
				r, err := confirm.Get(tx.Tx, p.ID)
				r.State = confirm.Applying
				if err != nil {
					return err
				}
				return confirm.Save(tx.Tx, r)
			}); err != nil {
				t.Fatal(err)
			}
			w.Restart()
			w.Settle()
			if s := w.state(p.ID); s != "applied" {
				t.Fatalf("%s", s)
			}
			w.revert(p.ID)
			w.Settle()
			if got := lists["nestbox's"].holds(w); got != "--a" || strings.Contains(readFile(t, w.local()), "Read") {
				t.Errorf("undone: %s; %s", got, readFile(t, w.local()))
			}
		})
	}
}

// Every item was there by the time of the yes: nothing is written, and that is said.
func TestSeveralSettingsThatAreSoAlreadyChangeNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.byCommand(changes.KindMany, raw(`{"changes":[{"key":"blacklist.flags","add":"--m"}]}`))
	if _, err := w.o.c.SettingsFiles().Edit(settings.HostFile, func(b []byte) ([]byte, error) {
		return settings.SetText(b, settings.HostFile, "", "blacklist.flags", `["--m", "--n"]`)
	}); err != nil {
		t.Fatal(err)
	}
	if st := w.confirmByCode(p); st.State != "applied" || st.Outcome != "Every setting was as asked for already." {
		t.Errorf("%+v", st)
	}
	if r := w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}); r.OK || !strings.Contains(r.Error.Message, "nothing to undo") {
		t.Errorf("%+v", r.Error)
	}
}

// An undoing says from which value it goes back: another one since is not taken away.
func TestAnUndoingDoesNotTakeAwayWhatCameAfterItWasShown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	p := w.byCommand(changes.KindClaudeSetting, raw(`{"folder":"web","key_path":"permissions.deny","add":"Read"}`))
	w.confirmByCode(p)
	w.Settle()
	back := w.proposed(w.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}))
	const now = `{"permissions":{"deny":["Read","Bash(rm:*)"]}}`
	w.holdLocal(now)
	w.confirmByCode(back)
	w.Settle()
	if got := w.record(back.ID); got.State != "failed" || !strings.Contains(got.Reason, "changed meanwhile") || readFile(t, w.local()) != now {
		t.Errorf("%s: %s; %s", got.State, got.Reason, readFile(t, w.local()))
	}
}

// A hand edit that nestbox has not taken up yet stays beside an item that is added.
func TestAnItemKeepsAHandEditOfItsList(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[blacklist]\nflags = [\"--a\"]\n")
	writeFile(t, w.Layout.HostSettings(), "schema = 2\n[blacklist]\nflags = [\"--a\", \"--hand\"]\n")
	w.confirmByCode(w.byCommand(changes.KindSetting, raw(`{"key":"blacklist.flags","add":"--b"}`)))
	if got := readFile(t, w.Layout.HostSettings()); !strings.Contains(got, `["--a", "--hand", "--b"]`) || lists["nestbox's"].holds(w) != "--a --b" {
		t.Errorf("the file holds %s; in force: %s", got, lists["nestbox's"].holds(w))
	}
}
