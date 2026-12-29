package setup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/purging"
	"nestbox/internal/switchlog"
)

// tree is what the folder dir holds, by the paths in it: the content of a file,
// where a link leads, and "a folder".
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		switch {
		case e.IsDir():
			out[rel] = "a folder"
		case e.Type()&fs.ModeSymlink != 0:
			to, err := os.Readlink(p)
			out[rel] = "a link to " + to
			return err
		default:
			b, err := os.ReadFile(p)
			out[rel] = "a file: " + string(b)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sameTree fails where dir no longer holds just what it held.
func sameTree(t *testing.T, dir string, was map[string]string) {
	t.Helper()
	now := tree(t, dir)
	for p, b := range was {
		if now[p] != b {
			t.Errorf("%s in %s changed: %d bytes, now %d", p, dir, len(b), len(now[p]))
		}
	}
	for p := range now {
		if _, ok := was[p]; !ok {
			t.Errorf("%s in %s is new", p, dir)
		}
	}
}

// put writes a file and the folders it lies in.
func (m *host) put(path, text string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		m.t.Fatal(err)
	}
	m.write(path, text)
}

// movedTo moves what is at p in the data location to the path to in the home and
// leaves a link.
func (m *host) movedTo(p, to string) {
	m.t.Helper()
	p, to = filepath.Join(m.lay.Data, p), filepath.Join(m.home, to)
	if err := errors.Join(os.MkdirAll(filepath.Dir(to), 0o700), os.Rename(p, to), os.Symlink(to, p)); err != nil {
		m.t.Fatal(err)
	}
}

func (m *host) wantGone(paths ...string) {
	m.t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err == nil {
			m.t.Errorf("%s is still there", p)
		}
	}
}

// staysAt is what a purge says of the place to of a link.
func staysAt(to, link string) string {
	return "Stays: nestbox's data at " + to + ", saved logins and secrets included; " + link + " is a link to it. Delete what you do not need there yourself.\n"
}

// A purge never goes through a link: only the link goes, and the place it leads to
// stays whole, nestbox's own data there too. The question and the result name it.
//
//gate:slow installs four times, each recording its steps
func TestAPurgeLeavesThePlaceOfALinkWhole(t *testing.T) {
	t.Parallel()
	const data = "~/.local/share/nestbox"
	for at, c := range map[string]struct{ to, holds string }{
		"":                 {"volume", "state/nestbox.db"},
		"state":            {"volume", "nestbox.db"},
		"extensions":       {"volume", "notes/record.json"},
		"state/nestbox.db": {"volume/own.db", "own.db"},
	} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		for p, text := range map[string]string{
			"extensions/notes/record.json": "{}", "extensions/notes/data/x": "x", "extensions/notes/lock": "",
			"secrets/extensions/notes/token": "s", "secrets/blocked/1": "b", "state/confirmed/host.toml": "",
			"state/backups/daily-20261211-080000.db": "a copy", "logs/keeper.jsonl": "{}\n",
		} {
			m.put(filepath.Join(m.lay.Data, p), text)
		}
		interpreter := filepath.Join(m.home, "python", "python3")
		m.put(interpreter, "the user's")
		venv := filepath.Join(m.lay.Data, "extensions", "notes", "versions", "1.0.0", ".venv", "bin")
		if err := errors.Join(os.MkdirAll(venv, 0o700), os.Symlink(interpreter, filepath.Join(venv, "python"))); err != nil {
			t.Fatal(err)
		}
		m.movedTo(at, c.to)
		volume := filepath.Join(m.home, "volume")
		m.put(filepath.Join(volume, "photo.jpg"), "the user's")
		m.put(filepath.Join(volume, "backups", "mine.db"), "the user's")
		was := tree(t, volume)
		if was[c.holds] == "" {
			t.Fatalf("%q: nothing of nestbox's lies at the place", at)
		}

		out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
		says := staysAt("~/"+c.to, filepath.Join(data, at))
		asks := " and deletes " + data + " and the entry folder ~/.local/share/nestbox-entry.\nKept: the folders' trust, Claude Code settings.\n" + says + "Continue? [y/N] "
		if err != nil || !strings.Contains(out, asks) || !strings.HasSuffix(out, "Continue? [y/N] nestbox is deleted.\n"+says) || strings.Contains(out, "warning:") {
			t.Errorf("%q: %v\n%s", at, err, out)
		}
		sameTree(t, volume, was)
		m.wantGone(m.lay.Data, m.lay.Entry, m.lay.Shortcut())
		if !hostswitch.FileExists(interpreter) {
			t.Errorf("%q: the interpreter that an extension links to is gone", at)
		}
	}
}

// A settings file that a person keeps elsewhere stays, and is named without a word
// of logins; a link that leads to another place in the data location, and one that
// is not nestbox's, is not named.
func TestAPurgeNamesALinkedSettingsFile(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.put(m.lay.HostSettings(), "")
	m.put(filepath.Join(m.home, "photos", "a.jpg"), "the user's")
	m.movedTo("config/host.toml", "dotfiles/host.toml")
	if err := errors.Join(os.Rename(m.lay.Logs(), filepath.Join(m.lay.Data, "written")), os.Symlink("written", m.lay.Logs()),
		os.Symlink(filepath.Join(m.home, "photos"), filepath.Join(m.lay.Data, "aside"))); err != nil {
		t.Fatal(err)
	}
	was := tree(t, m.home+"/photos")
	out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
	const says = "Stays: ~/dotfiles/host.toml; ~/.local/share/nestbox/config/host.toml is a link to it.\n"
	if err != nil || !strings.Contains(out, "Claude Code settings.\n"+says+"Continue?") || !strings.HasSuffix(out, "Continue? [y/N] nestbox is deleted.\n"+says) {
		t.Errorf("%v\n%s", err, out)
	}
	sameTree(t, m.home+"/photos", was)
	sameTree(t, filepath.Join(m.home, "dotfiles"), map[string]string{".": "a folder", "host.toml": "a file: "})
	m.wantGone(m.lay.Data)
}

// The database of a linked place says what else is nestbox's, on a second run too:
// a purge that could not delete the entry's folder or something of the data
// location leaves the links, and the next one ends it. The folder at the default
// place of the entry is the user's here.
//
//gate:slow installs four times, each recording its steps
func TestAPurgeBesideALinkedDatabaseThatFailsIsFinishedByTheNextOne(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root deletes where the mode forbids it")
	}
	for _, at := range []string{"state", "state/nestbox.db"} {
		for name, contents := range map[string]func(layout.Layout) error{"the entry": purging.Contents, "the data location": contentsStuck} {
			m := newHost(t, layout.Linux)
			m.cfg.EntryText = []byte("what the entry is\n")
			m.cfg.Entry = filepath.Join(m.home, "mine")
			m.mustRun()
			theirs, stuck := filepath.Join(m.lay.DefaultEntry(), "notes.md"), filepath.Join(m.home, "mine", ".claude")
			m.put(theirs, "the user's")
			m.put(filepath.Join(stuck, "settings.json"), "")
			m.put(filepath.Join(m.home, "mine", "CLAUDE.md"), string(m.cfg.EntryText))
			m.movedTo(at, "volume/"+filepath.Base(at))
			was := tree(t, filepath.Join(m.home, "volume"))
			if m.cfg.Contents = contents; name == "the entry" {
				if err := os.Chmod(stuck, 0o500); err != nil {
					t.Fatal(err)
				}
			}
			out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
			if err == nil || !strings.HasSuffix(err.Error(), "; run 'nestbox uninstall --purge' to finish it") || strings.Contains(out, "is deleted.") {
				t.Errorf("%s, %s: %v\n%s", at, name, err, out)
			}
			if !hostswitch.FileExists(m.lay.DB()) || !hostswitch.FileExists(m.lay.Bin()) || !entryplace.FileThere(m.lay.Shortcut()) {
				t.Errorf("%s, %s: the records, the program or its link are out of reach", at, name)
			}
			_ = os.Chmod(stuck, 0o700)
			m.cfg.Contents = nil
			if out, err = m.uninstall(config.UninstallOptions{Purge: true}, "y"); err != nil || !strings.Contains(out, "nestbox is deleted.\nStays: ") || strings.Contains(out, "warning:") {
				t.Errorf("%s, %s, again: %v\n%s", at, name, err, out)
			}
			m.wantGone(m.lay.Data, m.cfg.Entry)
			if !hostswitch.FileExists(theirs) {
				t.Errorf("%s, %s: the user's folder is gone", at, name)
			}
			sameTree(t, filepath.Join(m.home, "volume"), was)
		}
	}
}

// Where a link leads to a place whose database is away or damaged, a purge makes
// none there and takes none from a daily copy; the place is named all the same.
//
//gate:slow installs three times, each recording its steps
func TestAPurgeMakesNoDatabaseWhereALinkLeads(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(place string) error{
		"an empty mount point": func(place string) error { return os.Remove(filepath.Join(place, "own.db")) },
		"no folder at all":     func(place string) error { return os.Rename(place, place+" away") },
		"a damaged one": func(place string) error {
			return os.WriteFile(filepath.Join(place, "own.db"), []byte("garbage"), 0o600)
		},
	} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		b, err := os.ReadFile(m.lay.DB())
		if err != nil {
			t.Fatal(err)
		}
		m.put(filepath.Join(m.lay.DBBackups(), "daily-20261211-080000.db"), string(b))
		m.movedTo("state/nestbox.db", "disk/volume/own.db")
		disk := filepath.Join(m.home, "disk")
		if err := change(filepath.Join(disk, "volume")); err != nil {
			t.Fatal(err)
		}
		was := tree(t, disk)
		out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
		says := staysAt("~/disk/volume/own.db", "~/.local/share/nestbox/state/nestbox.db")
		if err != nil || !strings.Contains(out, says+"Continue?") || !strings.Contains(out, "nestbox is deleted.\n"+says) ||
			!strings.Contains(out, "warning: the records of what install wrote cannot be read") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		sameTree(t, disk, was)
		m.wantGone(m.lay.Data)
	}
}

// What the question named holds: where a link leads elsewhere after the yes, a
// purge ends with the place, and nothing is opened or written there or deleted.
//
//gate:slow installs three times, each recording its steps
func TestAPurgeEndsWhereALinkIsNotWhatItSaid(t *testing.T) {
	t.Parallel()
	const link = "~/.local/share/nestbox/state/nestbox.db"
	for name, c := range map[string]struct {
		change func(m *host, other string) error
		says   string
	}{
		"it leads elsewhere": {func(m *host, other string) error {
			return errors.Join(os.Remove(m.lay.DB()), os.Symlink(filepath.Join(other, "own.db"), m.lay.DB()))
		}, link + " leads to ~/other/own.db now, which was not so when you were asked"},
		"a new one": {func(m *host, other string) error {
			return errors.Join(os.RemoveAll(m.lay.HookLogs()), os.Symlink(other, m.lay.HookLogs()))
		}, "~/.local/share/nestbox/logs/hooks leads to ~/other now, which was not so when you were asked"},
		"it is gone": {func(m *host, other string) error { return os.Remove(m.lay.DB()) },
			link + " led to ~/volume/own.db when you were asked and does not now"},
	} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		m.movedTo("state/nestbox.db", "volume/own.db")
		other := filepath.Join(m.home, "other")
		b, err := os.ReadFile(m.lay.DB())
		if err != nil {
			t.Fatal(err)
		}
		m.put(filepath.Join(other, "own.db"), string(b))
		places := []string{filepath.Join(m.home, "volume"), other, m.lay.Data}
		was := map[string]map[string]string{}
		m.sh.onStop = func() {
			m.sh.onStop = nil
			if err := c.change(m, other); err != nil {
				t.Error(err)
			}
			for _, p := range places {
				was[p] = tree(t, p)
			}
		}
		out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
		if err == nil || err.Error() != "uninstall did not finish: "+c.says+", so nothing was deleted; run 'nestbox uninstall --purge' to finish it" || strings.Contains(out, "is deleted.") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		for _, p := range places {
			sameTree(t, p, was[p])
		}
		if !hostswitch.FileExists(m.lay.Entry) {
			t.Errorf("%s: the entry's folder is gone", name)
		}
	}
}

// Where a purge has waited for a switch, a link that is new by then is asked about.
func TestAPurgeAsksAgainWhereALinkIsNew(t *testing.T) {
	t.Parallel()
	m := switching(t, layout.Linux, switchlog.StageConvert, keeperDriver())
	was := map[string]string{}
	out, _, err := m.waiting(config.UninstallOptions{Purge: true}, func(waited time.Duration) {
		if waited == time.Minute {
			m.movedTo("extensions", "volume")
			was = tree(t, filepath.Join(m.home, "volume"))
			m.ends(switchlog.OutcomeReturned, switchlog.CodeConvertFailed)
		}
	}, "y", "y")
	says := staysAt("~/volume", "~/.local/share/nestbox/extensions")
	if err != nil || strings.Count(out, "Continue?") != 2 || strings.Count(out, says) != 2 || !strings.Contains(out, "nestbox is deleted.\n"+says) {
		t.Errorf("%v\n%s", err, out)
	}
	sameTree(t, filepath.Join(m.home, "volume"), was)
}

// The entry's folder does not go whole where a place that stays lies in it, and
// nothing of it goes where it lies in such a place, though nestbox made it.
//
//gate:slow installs seven times, each recording its steps
func TestAPurgeLeavesAPlaceInTheEntrysFolder(t *testing.T) {
	t.Parallel()
	const own = "what the entry is\n"
	for name, c := range map[string]struct {
		entry, at, to string // the entry's folder, and what is moved where, in the home
		theirs        bool   // the entry's folder was there before
		kept, deletes string
		goes          []string // of the folder that the place or the entry lies in
	}{
		"in a given one": {entry: "mine", at: "state", to: "mine/state", goes: []string{"CLAUDE.md"},
			kept: "~/mine (~/mine/state in it stays)", deletes: " and what nestbox put in ~/mine (CLAUDE.md)"},
		"in the default one": {entry: ".local/share/nestbox-entry", at: "state/nestbox.db", to: ".local/share/nestbox-entry/own.db", goes: []string{"CLAUDE.md"},
			kept: "~/.local/share/nestbox-entry (~/.local/share/nestbox-entry/own.db in it stays)", deletes: " and what nestbox put in ~/.local/share/nestbox-entry (CLAUDE.md)"},
		"where its settings lie": {entry: "mine", at: "state", to: "mine/.claude", theirs: true, goes: []string{"CLAUDE.md"},
			kept: "~/mine (not created by nestbox)", deletes: " and what nestbox put in ~/mine (CLAUDE.md)"},
		"in place of the folder of its settings": {entry: "mine", at: "logs/hooks", to: "mine/.claude", theirs: true, goes: []string{"CLAUDE.md"},
			kept: "~/mine (not created by nestbox)", deletes: " and what nestbox put in ~/mine (CLAUDE.md)"},
		"around it":            {entry: "stuff/mine", at: "extensions", to: "stuff", kept: "~/stuff/mine (it lies in ~/stuff, which stays)"},
		"around it, by a link": {entry: "way/mine", at: "extensions", to: "stuff", kept: "~/way/mine (it lies in ~/stuff, which stays)"},
		"the same":             {entry: "mine", at: "logs", to: "mine", kept: "~/mine (it lies in ~/mine, which stays)"},
	} {
		m := newHost(t, layout.Linux)
		m.cfg.EntryText = []byte(own)
		m.cfg.Entry = filepath.Join(m.home, c.entry)
		place, top := filepath.Join(m.home, c.to), filepath.Join(m.home, strings.SplitAfter(c.to, "/")[0])
		if strings.HasPrefix(c.entry, ".local") {
			top = m.cfg.Entry
		}
		if name == "around it, by a link" {
			if err := errors.Join(os.MkdirAll(filepath.Join(place, "sub"), 0o700), os.Symlink(filepath.Join(place, "sub"), filepath.Join(m.home, "way"))); err != nil {
				t.Fatal(err)
			}
		}
		if c.theirs {
			m.put(filepath.Join(m.cfg.Entry, "notes.md"), "the user's")
		}
		m.mustRun()
		m.put(filepath.Join(m.cfg.Entry, "CLAUDE.md"), own)
		from := filepath.Join(m.lay.Data, c.at)
		if fi, err := os.Stat(place); err == nil && fi.IsDir() { // its content goes there
			inside, err := os.ReadDir(from)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range inside {
				if err := os.Rename(filepath.Join(from, e.Name()), filepath.Join(place, e.Name())); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(os.Remove(from), os.Symlink(place, from)); err != nil {
				t.Fatal(err)
			}
		} else {
			m.movedTo(c.at, c.to)
		}
		if fi, err := os.Stat(place); err == nil && fi.IsDir() && c.at != "logs/hooks" { // which is empty
			m.put(filepath.Join(place, "photo.jpg"), "the user's")
			m.put(filepath.Join(place, "settings.json"), "{}")
		}
		was := tree(t, top)
		for _, p := range c.goes {
			if was[p] == "" {
				t.Fatalf("%s: %s is not there", name, p)
			}
			delete(was, p)
		}
		out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
		if err != nil || !strings.Contains(out, " and deletes ~/.local/share/nestbox"+c.deletes+".\nKept: the entry folder "+c.kept+", the folders' trust, Claude Code settings.\nStays: ") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		sameTree(t, top, was)
		m.wantGone(m.lay.Data)
	}
}

// A folder without rights can hide a link that leads out of the data location. The
// purge finds it before anything is deleted, ends and names it, and the next one says
// what stays before its question.
//
//gate:slow installs three times, each recording its steps
func TestAPurgeFindsALinkInAFolderWithoutRights(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	for name, c := range map[string]struct {
		folder, link func(*host) string
		to           string
	}{
		"secrets":            {func(m *host) string { return m.lay.Secrets() }, func(m *host) string { return m.lay.ExtensionSecrets("") }, "volume/secrets"},
		"an extension's":     {func(m *host) string { return m.lay.Extensions() }, func(m *host) string { return m.lay.Extension("notes") }, "volume/notes"},
		"the entry's folder": {func(m *host) string { return m.lay.Secrets() }, func(m *host) string { return m.lay.ExtensionSecrets("") }, "mine/secrets"},
	} {
		m := newHost(t, layout.Linux)
		m.cfg.EntryText = []byte("what the entry is\n")
		m.cfg.Entry = filepath.Join(m.home, "mine")
		m.mustRun()
		folder, link, to := c.folder(m), c.link(m), filepath.Join(m.home, filepath.FromSlash(c.to))
		m.put(filepath.Join(to, "kept"), "made up")
		if err := errors.Join(os.MkdirAll(folder, 0o700), os.RemoveAll(link), os.Symlink(to, link), os.Chmod(folder, 0)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(folder, 0o700) })
		out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
		if want := "~/" + strings.TrimPrefix(link, m.home+"/") + " leads to ~/" + c.to + " now, which was not so when you were asked, so nothing was deleted; run '"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		if !hostswitch.FileExists(m.lay.DB()) || !hostswitch.FileExists(m.lay.Bin()) || !hostswitch.FileExists(m.cfg.Entry) {
			t.Errorf("%s: something was deleted", name)
		}
		if out, err = m.uninstall(config.UninstallOptions{Purge: true}, "y"); err != nil || strings.Count(out, "Stays: nestbox's data at ~/"+c.to) != 2 {
			t.Errorf("%s, again: %v\n%s", name, err, out)
		}
		m.wantGone(m.lay.Data)
		if !hostswitch.FileExists(filepath.Join(to, "kept")) {
			t.Errorf("%s: what the link leads to is gone", name)
		}
	}
}

// Daily copies kept on a volume that is away, or in the place of whose folder a
// file lies, keep nobody from uninstalling.
//
//gate:slow installs four times, each recording its steps
func TestUninstallWhereTheFolderOfTheDailyCopiesIsAway(t *testing.T) {
	t.Parallel()
	for _, purge := range []bool{false, true} {
		for _, to := range []string{"away/backups", "photo.jpg"} {
			m := newHost(t, layout.Linux)
			m.mustRun()
			m.put(filepath.Join(m.home, "photo.jpg"), "the user's")
			copies := m.lay.DBBackups()
			if err := errors.Join(os.RemoveAll(copies), os.Symlink(filepath.Join(m.home, to), copies)); err != nil {
				t.Fatal(err)
			}
			out, err := m.uninstall(config.UninstallOptions{Purge: purge}, "y")
			if err != nil || strings.Contains(out, "warning:") {
				t.Errorf("purge %v, %s: %v\n%s", purge, to, err, out)
			}
			m.wantRemoved(true)
			if hostswitch.FileExists(m.lay.Data) == purge || !hostswitch.FileExists(filepath.Join(m.home, "photo.jpg")) || hostswitch.FileExists(filepath.Join(m.home, "away")) {
				t.Errorf("purge %v, %s: the wrong things are left", purge, to)
			}
			if !purge {
				if err := os.Remove(copies); err != nil {
					t.Fatal(err)
				}
				if rows := m.rows(""); rows[stepSystemService] != "" {
					t.Errorf("%s: the records still say %v", to, rows)
				}
			}
		}
	}
}

// A purge changes nothing at the place of a link, not even the mode of the folder,
// and the less so on a no.
//
//gate:slow installs twice, each recording its steps
func TestAPurgeLeavesTheModeOfALinkedFolder(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"state", "state/backups"} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		m.movedTo(at, "volume")
		volume := filepath.Join(m.home, "volume")
		if err := os.Chmod(volume, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, answer := range []string{"n", "y"} {
			if out, err := m.uninstall(config.UninstallOptions{Purge: true}, answer); err != nil {
				t.Errorf("%s: %v\n%s", at, err, out)
			}
			if fi, err := os.Stat(volume); err != nil || fi.Mode().Perm() != 0o755 {
				t.Errorf("%s, after %s: %v, %v", at, answer, fi.Mode(), err)
			}
		}
	}
}
