package versions

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/download"
	"nestbox/internal/extension"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/nestbox"
)

// The versions of an extension stay as those of the programs do: the one in use, the one
// before it and one that a kept backup set names; none goes while a command is at work on
// the extension, nor while its record cannot be read.
func TestTheVersionsOfAnExtensionAreSweptToo(t *testing.T) {
	t.Parallel()
	x := &idle{}
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Folders: []string{"web"}}, x, New(Options{
		Claude:  []claude.Option{claude.WithDist(func(core.Core) (download.Dist, error) { return nil, os.ErrNotExist })},
		Nestbox: []nestbox.Option{nestbox.WithoutKeys()}}))
	folder := h.Layout.ExtensionVersion("notes", "")
	fill := func() {
		for _, v := range []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", ".before-1.3.0"} {
			if err := os.MkdirAll(filepath.Join(folder, v), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	left := func() (out []string) {
		x.c.Notify(core.NotifySweep, nil)
		h.Settle()
		entries, _ := os.ReadDir(folder)
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	}
	want := func(when string, versions ...string) {
		t.Helper()
		if got := left(); !slices.Equal(got, append([]string{".before-1.3.0"}, versions...)) {
			t.Errorf("%s: %v, want %v", when, got, versions)
		}
	}
	record := func(change func(*extension.Row)) {
		t.Helper()
		if err := coretest.ChangeExtension(h.Layout, "notes", change); err != nil {
			t.Fatal(err)
		}
		core.Extensions(x.c).Changed("notes")
		h.Settle()
	}
	record(func(r *extension.Row) {
		r.Record = extension.Record{Version: "1.3.0", Previous: "1.2.0", Source: extension.Source{Kind: extension.FromGit, Address: "https://git.example/notes"}}
	})
	fill()
	release, err := extension.TryLockExtension(h.Layout, "notes")
	if err != nil {
		t.Fatal(err)
	}
	want("while a command is at work", "1.0.0", "1.1.0", "1.2.0", "1.3.0")
	release()
	set := h.Layout.BackupSet("set-20270302T141007Z-0.4.1")
	if err := errors.Join(os.MkdirAll(set, 0o700), switchlog.WriteList(set, &switchlog.List{ID: filepath.Base(set),
		Versions: switchlog.Versions{Extensions: map[string]string{"notes": "1.0.0", "other": "1.1.0"}}})); err != nil {
		t.Fatal(err)
	}
	record(func(r *extension.Row) { r.Unread = "damaged" })
	want("with a record that cannot be read", "1.0.0", "1.1.0", "1.2.0", "1.3.0")
	record(func(r *extension.Row) { r.Unread = "" })
	want("with a set", "1.0.0", "1.2.0", "1.3.0")
	if err := os.RemoveAll(set); err != nil {
		t.Fatal(err)
	}
	want("without it", "1.2.0", "1.3.0")
}

// The query answers with both programs, before and after a look for new versions, which
// ends also where nothing can be reached.
func TestTheVersionQueryAnswersForBothPrograms(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Folders: []string{"web"}}, &idle{}, New(Options{
		Claude:  []claude.Option{claude.WithDist(func(core.Core) (download.Dist, error) { return nil, os.ErrNotExist })},
		Nestbox: []nestbox.Option{nestbox.WithoutKeys()}}))
	for _, check := range []bool{false, true} {
		var v api.VersionForm
		h.Decode(h.Call(coretest.Terminal(), true, OpVersion, VersionArgs{Check: check}), &v)
		if v.Version != "0.5.0" || v.Nestbox == nil || v.Nestbox.Reason != "no_release_key" || v.Nestbox.Mode != "off" || v.ClaudeCode == nil || v.ClaudeCode.State != "unavailable" ||
			v.ClaudeCode.Missing == nil {
			t.Errorf("check %v: %+v, %+v, %+v", check, v, v.Nestbox, v.ClaudeCode)
		}
	}
}
