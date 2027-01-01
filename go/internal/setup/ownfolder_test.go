package setup

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/hostswitch"
)

// contentOf is what a folder holds: each file with its text, each folder and link.
func contentOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		switch {
		case d.IsDir():
			out[rel] = "a folder"
		case d.Type()&os.ModeSymlink != 0:
			to, _ := os.Readlink(p)
			out[rel] = "to " + to
		default:
			b, _ := os.ReadFile(p)
			out[rel] = string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// wardenWrites puts into the entry's folder what the warden and a confirmed write do.
func (m *host) wardenWrites() {
	m.t.Helper()
	dir := m.entryRecord().Path
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o700); err != nil {
		m.t.Fatal(err)
	}
	for name, text := range map[string]string{"CLAUDE.md": testEntryText, ".claude/settings.json": "{\"model\":\"opus\"}\n"} {
		if p := filepath.Join(dir, name); !hostswitch.FileExists(p) {
			m.write(p, text)
		}
	}
}

func (m *host) removes(purge bool) string {
	m.t.Helper()
	out, err := m.uninstall(config.UninstallOptions{Purge: purge}, "y", "y")
	if err != nil {
		m.t.Fatalf("uninstall, purge %v: %v\n%s", purge, err, out)
	}
	return out
}

// A folder that the user made and gave by --entry is there after a purge, with all they
// put into it, whenever they made it and whatever they put there when: before the first
// install, while nestbox used it, between two installs, or in place of one that nestbox
// had made. So is one at the default place that the user made a link of.
//
//gate:slow two installs and two uninstalls in every case, each recording its steps
func TestAPurgeTakesNoFolderOfTheUsers(t *testing.T) {
	t.Parallel()
	mine := func(t *testing.T, dir string) {
		if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mkdir := func(t *testing.T, dir string) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	anew := func(t *testing.T, dir string) {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		mkdir(t, dir)
	}
	type at = func(t *testing.T, dir string)
	for name, c := range map[string]struct {
		before, during, between, again at
		defaults                       bool
		once                           bool     // one install alone
		left                           []string // the user's files
	}{
		"nestbox's, a file, one install":       {during: mine, once: true, left: []string{"notes.txt"}},
		"empty, one install":                   {before: mkdir, once: true},
		"empty, before":                        {before: mkdir},
		"with a file, before":                  {before: func(t *testing.T, d string) { mkdir(t, d); mine(t, d) }, left: []string{"notes.txt"}},
		"empty, a file while nestbox runs":     {before: mkdir, during: mine, left: []string{"notes.txt"}},
		"empty, a file between":                {before: mkdir, between: mine, left: []string{"notes.txt"}},
		"empty, a file after the second":       {before: mkdir, again: mine, left: []string{"notes.txt"}},
		"nestbox's, a file while it runs":      {during: mine, left: []string{"notes.txt"}},
		"nestbox's, a file between":            {between: mine, left: []string{"notes.txt"}},
		"nestbox's, a file after the second":   {again: mine, left: []string{"notes.txt"}},
		"nestbox's, made anew between":         {between: anew},
		"nestbox's, made anew with a file":     {between: func(t *testing.T, d string) { anew(t, d); mine(t, d) }, left: []string{"notes.txt"}},
		"nestbox's, a file that came and went": {between: func(t *testing.T, d string) { mine(t, d); _ = os.Remove(filepath.Join(d, "notes.txt")) }},
		"nestbox's, moved and a link in its place": {between: func(t *testing.T, d string) {
			to := place(t, nil)
			if err := os.Remove(to); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(d, to); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(to, d); err != nil {
				t.Fatal(err)
			}
		}},
		"the default place, a link": {before: func(t *testing.T, d string) {
			mkdir(t, filepath.Dir(d))
			if err := os.Symlink(place(t, nil), d); err != nil {
				t.Fatal(err)
			}
		}, defaults: true},
		"the default place, with a file": {before: func(t *testing.T, d string) { mkdir(t, d); mine(t, d) }, defaults: true, left: []string{"notes.txt"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, layout.Linux)
			dir := filepath.Join(place(t, nil), "entry")
			m.withEntry(dir)
			if c.defaults {
				dir = m.lay.DefaultEntry()
				m.cfg.Entry = ""
			}
			do := func(f at) {
				if f != nil {
					f(t, dir)
				}
			}
			do(c.before)
			m.mustRun()
			m.wardenWrites()
			do(c.during)
			if !c.once {
				m.removes(false)
				do(c.between)
				m.mustRun()
				m.wardenWrites()
				do(c.again)
			}
			out := m.removes(true)
			if !hostswitch.FileExists(dir) {
				t.Fatalf("the folder is gone:\n%s", out)
			}
			got := contentOf(t, dir)
			for _, f := range c.left {
				if got[f] != "mine\n" {
					t.Errorf("%s is %q", f, got[f])
				}
			}
			if _, there := got["CLAUDE.md"]; there {
				t.Error("nestbox's own text is still there")
			}
			if !strings.Contains(out, "\nKept: the entry folder ") {
				t.Errorf("it is not said to be kept:\n%s", out)
			}
		})
	}
}

// A folder that nestbox made at a place given to it goes with a purge, over any number
// of installs and at once after an uninstall that kept the data, and a later install
// asks nothing about nestbox's own text there.
//
//gate:slow installs and uninstalls in every case, each recording its steps
func TestAFolderThatNestboxMadeAtAGivenPlaceIsKnownAgain(t *testing.T) {
	t.Parallel()
	for name, installs := range map[string]int{"once": 1, "again": 2, "a third time": 3} {
		for _, purgeAlone := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", purged after an uninstall"}[purgeAlone], func(t *testing.T) {
				t.Parallel()
				m := newHost(t, layout.Linux)
				dir := filepath.Join(place(t, nil), "new", "entry")
				m.withEntry(dir)
				for i := range installs {
					if i > 0 {
						m.removes(false)
					}
					m.cfg.Terminal = true
					m.mustRun()
					if out := m.out.String() + m.warn.String(); strings.Contains(out, "[y/N]") || strings.Contains(out, "Kept your CLAUDE.md") || strings.Contains(out, "not empty") {
						t.Errorf("install %d:\n%s", i+1, out)
					}
					if p := m.entryRecord(); !p.Created || p.Made || p.ClaudeMD != "" {
						t.Errorf("install %d recorded %+v", i+1, p)
					}
					if rows := m.rows(entryplace.RowEntryMade); len(rows) != 0 {
						t.Errorf("install %d left %v", i+1, rows)
					}
					m.wardenWrites()
				}
				if purgeAlone {
					m.removes(false)
				}
				out := m.removes(true)
				if hostswitch.FileExists(dir) || !hostswitch.FileExists(filepath.Dir(dir)) {
					t.Errorf("the folder is there: %v, the one above it: %v\n%s", hostswitch.FileExists(dir), hostswitch.FileExists(filepath.Dir(dir)), out)
				}
				if !strings.Contains(out, " and the entry folder "+dir+".") {
					t.Errorf("the statement does not name it:\n%s", out)
				}
			})
		}
	}
}

// Nestbox's own text is known at any place without a question, that of an earlier version
// too; another text is asked about.
func TestNestboxsOwnTextIsNotAskedAbout(t *testing.T) {
	t.Parallel()
	for text, asks := range map[string]bool{testEntryText: false, "an earlier text\n": false, "mine\n": true, testEntryText + "and mine\n": true} {
		m := newHost(t, layout.Linux)
		dir := place(t, map[string]string{"CLAUDE.md": text, "notes.txt": "mine\n"})
		m.withEntry(dir)
		m.cfg.OwnText = func(b []byte) bool { return string(b) == testEntryText || string(b) == "an earlier text\n" }
		m.answering("n")
		m.mustRun()
		if asked := strings.Contains(m.out.String(), "Overwrite "); asked != asks {
			t.Errorf("%q: asked %v\n%s", text, asked, m.out)
		}
		m.removes(true)
		want := map[string]string{".": "a folder", "notes.txt": "mine\n"}
		if asks {
			want["CLAUDE.md"] = text
		}
		if got := contentOf(t, dir); !maps.Equal(got, want) {
			t.Errorf("%q: after a purge %v", text, got)
		}
	}
}

// Text that the user wrote over nestbox's in a folder of theirs stays with a purge.
func TestATextThatTheUserChangedStays(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	dir := place(t, nil)
	m.withEntry(dir)
	m.mustRun()
	m.wardenWrites()
	m.write(filepath.Join(dir, "CLAUDE.md"), "mine now\n")
	m.removes(true)
	if got := contentOf(t, dir)["CLAUDE.md"]; got != "mine now\n" {
		t.Errorf("it is %q", got)
	}
}

// Two installs of one user: what one recorded of a folder that it left does not hold once
// the other has taken it as its entry.
func TestAFolderThatAnotherInstallTookStays(t *testing.T) {
	t.Parallel()
	for _, theirs := range []bool{false, true} { // the other install uses it still
		one, two := newHost(t, layout.Linux), newHost(t, layout.Linux)
		dir := filepath.Join(place(t, nil), "entry")
		one.withEntry(dir)
		one.mustRun()
		one.wardenWrites()
		one.removes(false)
		two.withEntry(dir)
		two.answering("y")
		two.mustRun()
		if p := two.entryRecord(); p.Created {
			t.Errorf("the other install recorded %+v", p)
		}
		two.wardenWrites()
		if !theirs {
			two.removes(true)
			if !hostswitch.FileExists(dir) {
				t.Fatal("the other install deleted the folder")
			}
		}
		was := contentOf(t, dir)
		out := one.removes(true)
		if !hostswitch.FileExists(dir) {
			t.Errorf("the other uses it %v: %v is gone\n%s", theirs, was, out)
		} else if got := contentOf(t, dir); !maps.Equal(got, was) {
			t.Errorf("the other uses it %v: %v is left of %v\n%s", theirs, got, was, out)
		}
	}
}

// Where a first install did not get to its system service, a folder that the user put
// something into meanwhile is theirs from then on, at the default place too, even when
// that is gone again.
func TestARecordedFolderIsLookedAtAgainBeforeNestboxRuns(t *testing.T) {
	t.Parallel()
	for _, given := range []bool{false, true} {
		for _, stays := range []bool{false, true} {
			t.Run(fmt.Sprintf("given %v, stays %v", given, stays), func(t *testing.T) {
				t.Parallel()
				m := newHost(t, layout.Linux)
				dir := m.lay.DefaultEntry()
				if given {
					dir = filepath.Join(place(t, nil), "entry")
					m.withEntry(dir)
				}
				m.loggedOutNow()
				if err := m.run(); err == nil {
					t.Fatal("install ended without a login")
				}
				if p := m.entryRecord(); !p.Created || p.Made == given {
					t.Fatalf("recorded %+v", p)
				}
				m.write(filepath.Join(dir, "notes.txt"), "mine\n")
				m.write(filepath.Join(dir, "CLAUDE.md"), "mine too\n")
				m.claude.statuses, m.claude.asked = []claudecli.Auth{loggedIn}, 0
				m.answering("n")
				m.mustRun()
				if out := m.out.String() + m.warn.String(); strings.Count(out, "is not empty.") != 1 || strings.Count(out, "[y/N]") != 1 {
					t.Errorf("it says\n%s", out)
				}
				if p := m.entryRecord(); p.Created || p.Made || p.ClaudeMD != entryplace.ClaudeMDKept {
					t.Errorf("recorded %+v", p)
				}
				if !stays {
					_ = os.Remove(filepath.Join(dir, "notes.txt"))
				}
				m.mustRun() // nothing is asked again, and the system service is registered now
				if strings.Contains(m.out.String()+m.warn.String(), "[y/N]") {
					t.Error("asked again")
				}
				m.removes(true)
				got := slices.Sorted(maps.Keys(contentOf(t, dir)))
				want := []string{".", "CLAUDE.md"}
				if stays {
					want = append(want, "notes.txt")
				}
				if !slices.Equal(got, want) {
					t.Errorf("given %v: left %v", given, got)
				}
			})
		}
	}
}

// A file that comes into nestbox's folder while the question stands keeps the folder: the
// purge says so and is finished by the next one, which names it.
func TestAFileThatComesWhileTheQuestionStandsIsNotDeleted(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	dir := filepath.Join(place(t, nil), "entry")
	m.withEntry(dir)
	m.mustRun()
	m.wardenWrites()
	stopped := m.sh.onStop
	m.sh.onStop = func() {
		m.write(filepath.Join(dir, "notes.txt"), "mine\n")
		if stopped != nil {
			stopped()
		}
	}
	out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
	if err == nil || !strings.Contains(out, "it holds more than nestbox's own files now, which was not so when you were asked") || !hostswitch.FileExists(m.lay.DB()) {
		t.Fatalf("%v\n%s", err, out)
	}
	m.sh.onStop = stopped
	m.removes(true)
	if got := contentOf(t, dir)["notes.txt"]; got != "mine\n" || hostswitch.FileExists(m.lay.Data) {
		t.Errorf("notes.txt is %q, the data location is there: %v", got, hostswitch.FileExists(m.lay.Data))
	}
}

// The purge after an uninstall takes the entry's folder that was used last, not one of an
// install before.
func TestAPurgeAfterAnUninstallTakesTheEntryUsedLast(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	dir := filepath.Join(place(t, nil), "entry")
	m.withEntry(dir)
	m.mustRun()
	m.wardenWrites()
	m.removes(false)
	m.cfg.Entry = ""
	m.mustRun()
	m.wardenWrites()
	m.removes(false)
	if out := m.removes(true); !hostswitch.FileExists(dir) || hostswitch.FileExists(m.lay.DefaultEntry()) || strings.Contains(out, dir) {
		t.Errorf("the first is there: %v, the last: %v\n%s", hostswitch.FileExists(dir), hostswitch.FileExists(m.lay.DefaultEntry()), out)
	}
}

// A purge of a folder that only the record of an uninstall names is finished by the next
// one, whatever of it had gone.
func TestAPurgeOfALeftFolderThatFailsIsFinishedByTheNextOne(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root deletes where the mode forbids it")
	}
	for _, stuck := range []string{"..", ".", ".claude"} {
		t.Run(stuck, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, layout.Linux)
			dir := filepath.Join(place(t, nil), "entry")
			m.withEntry(dir)
			m.mustRun()
			m.wardenWrites()
			m.removes(false)
			at := filepath.Join(dir, stuck)
			if err := os.Chmod(at, 0o500); err != nil {
				t.Fatal(err)
			}
			if out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y"); err == nil || !hostswitch.FileExists(m.lay.DB()) {
				t.Errorf("%s: %v\n%s", stuck, err, out)
			}
			_ = os.Chmod(at, 0o700)
			if out := m.removes(true); hostswitch.FileExists(dir) || !strings.Contains(out, " and the entry folder "+dir+".") {
				t.Errorf("%s, again: the folder is there: %v\n%s", stuck, hostswitch.FileExists(dir), out)
			}
		})
	}
}

// Text that the user writes over nestbox's while the question stands is not deleted.
func TestATextThatIsChangedWhileTheQuestionStandsStays(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	dir := place(t, map[string]string{"notes.txt": "mine\n"})
	m.withEntry(dir)
	m.mustRun()
	m.wardenWrites()
	text := filepath.Join(dir, "CLAUDE.md")
	m.sh.onStop = func() { m.write(text, "mine now\n") }
	out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
	if err == nil || !strings.Contains(out, "CLAUDE.md is not nestbox's text now, as it was when you were asked") {
		t.Errorf("%v\n%s", err, out)
	}
	m.sh.onStop = nil
	m.removes(true)
	if got := readText(t, text); got != "mine now\n" || hostswitch.FileExists(m.lay.Data) {
		t.Errorf("it is %q, the data location is there: %v", got, hostswitch.FileExists(m.lay.Data))
	}
}

// A folder that was given is looked into also once the data location has moved beside it.
func TestAGivenFolderAtWhatBecomesTheDefaultPlaceIsLookedInto(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	dir := filepath.Join(place(t, nil), "nestbox-entry")
	m.withEntry(dir)
	m.mustRun()
	m.write(filepath.Join(dir, "notes.txt"), "mine\n")
	p, moved := m.entryRecord(), m.lay
	moved.Data = filepath.Join(filepath.Dir(dir), "nestbox")
	if moved.DefaultEntry() != dir || p.Whole(moved, m.cfg.IsOwnText) {
		t.Errorf("%+v counts as whole at %s", p, moved.DefaultEntry())
	}
}

// Nothing tells who wrote the settings in a folder of the user's, so they stay with a
// purge, and the statement does not name them.
func TestThePurgeLeavesTheSettingsInAFolderOfTheUsers(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	dir := place(t, nil)
	m.withEntry(dir)
	m.mustRun()
	m.wardenWrites()
	out := m.removes(true)
	want := map[string]string{".": "a folder", ".claude": "a folder", ".claude/settings.json": "{\"model\":\"opus\"}\n"}
	if got := contentOf(t, dir); !maps.Equal(got, want) {
		t.Errorf("left %v", got)
	}
	if says := " and what nestbox put in " + dir + " (CLAUDE.md).\nKept: the entry folder " + dir + " (not created by nestbox), "; !strings.Contains(out, says) {
		t.Errorf("it says\n%s", out)
	}
}
