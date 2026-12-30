package setup

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/records"
	"nestbox/internal/store"
)

const testEntryText = "# the entry's own text\n"

// place makes an empty folder outside the host's home for --entry; with
// files it holds them (name to content).
func place(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nbent")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700); os.RemoveAll(dir) })
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// withEntry gives the host's installs the option --entry dir and the
// entry's own text.
func (m *host) withEntry(dir string) {
	m.cfg.Entry = dir
	m.cfg.EntryText = []byte(testEntryText)
}

// answering makes the next installs run in a terminal with the lines typed.
func (m *host) answering(lines ...string) {
	m.cfg.Terminal = true
	m.in.Reset()
	m.in.WriteString(strings.Join(lines, "\n") + "\n")
}

// entryRecord is the recorded place, failing the test when there is none.
func (m *host) entryRecord() entryplace.Place {
	m.t.Helper()
	p, ok, err := entryplace.Recorded(m.lay, 1)
	if err != nil || !ok {
		m.t.Fatalf("no recorded entry place (%v): %v", err, m.rows(""))
	}
	return p
}

func readText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTheDefaultPlaceIsRecordedAsCreatedByNestbox(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if _, ok, err := entryplace.Recorded(m.lay, 1); ok || err != nil {
		t.Fatalf("a place is recorded before install: %v %v", ok, err)
	}
	m.mustRun()
	got := m.entryRecord()
	if got.Path != m.lay.DefaultEntry() || !got.Created || got.ClaudeMD != "" {
		t.Fatalf("recorded %+v", got)
	}
	if !hostswitch.FileExists(m.lay.Entry) {
		t.Fatal("the default entry folder was not made")
	}
}

//gate:slow two installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestTheEntryGoesToTheGivenPlaceWhichIsRecordedAndTrusted(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	dir := filepath.Join(place(t, nil), "new", "entry")
	m.withEntry(dir)
	m.mustRun()
	got := m.entryRecord()
	if got.Path != dir || !got.Created {
		t.Fatalf("recorded %+v, want %s created", got, dir)
	}
	if !hostswitch.FileExists(dir) || hostswitch.FileExists(m.lay.DefaultEntry()) {
		t.Fatalf("the folder is not at the given place only: given %v, default %v", hostswitch.FileExists(dir), hostswitch.FileExists(m.lay.DefaultEntry()))
	}
	real, _ := filepath.EvalSymlinks(dir)
	if !m.trusted(real) || m.trusted(m.lay.DefaultEntry()) {
		t.Errorf("the trust is not written for the given place: %v", m.globalDoc()["projects"])
	}
	if strings.Contains(m.out.String(), "[y/N]") || strings.Contains(m.warn.String(), "not empty") {
		t.Errorf("a new folder was asked or noted about:\n%s", m.out)
	}
}

func TestANonEmptyFolderWithoutAClaudeMDIsAcceptedWithOneLineAndNoQuestion(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	dir := place(t, map[string]string{"notes.txt": "mine\n", ".claude/settings.json": "{\"model\":\"x\"}\n"})
	m.withEntry(dir)
	m.mustRun()
	out := m.out.String() + m.warn.String()
	if strings.Count(out, "is not empty") != 1 || strings.Contains(out, "[y/N]") {
		t.Fatalf("want one line saying the folder is not empty and no question:\n%s", out)
	}
	if got := m.entryRecord(); got.Created || got.Path != dir || got.ClaudeMD != "" {
		t.Fatalf("recorded %+v", got)
	}
	if readText(t, filepath.Join(dir, "notes.txt")) != "mine\n" || readText(t, filepath.Join(dir, ".claude", "settings.json")) != "{\"model\":\"x\"}\n" {
		t.Fatal("a file that was there changed")
	}
	if hostswitch.FileExists(filepath.Join(dir, "CLAUDE.md")) {
		t.Error("install wrote a CLAUDE.md itself; the warden writes it where none is")
	}
}

//gate:slow eight installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAClaudeMDAlreadyThereIsOverwrittenOnlyOnYesAndARerunDoesNotAskAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		terminal bool
		answer   string
		want     string // the file afterwards
		recorded string
	}{
		{"yes", true, "y", testEntryText, entryplace.ClaudeMDOverwritten},
		{"YES in capitals", true, "YES", testEntryText, entryplace.ClaudeMDOverwritten},
		{"no", true, "n", "mine\n", entryplace.ClaudeMDKept},
		{"an empty answer is the default no", true, "", "mine\n", entryplace.ClaudeMDKept},
		{"no terminal", false, "y", "mine\n", entryplace.ClaudeMDKept},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, layout.Linux)
			dir := place(t, map[string]string{"CLAUDE.md": "mine\n"})
			m.withEntry(dir)
			m.answering(c.answer)
			m.cfg.Terminal = c.terminal
			m.mustRun()
			out := m.out.String() + m.warn.String()
			asked := strings.Count(out, "[y/N]")
			if c.terminal && asked != 1 || !c.terminal && asked != 0 {
				t.Errorf("asked %d times:\n%s", asked, out)
			}
			if got := readText(t, filepath.Join(dir, "CLAUDE.md")); got != c.want {
				t.Errorf("CLAUDE.md is %q, want %q", got, c.want)
			}
			// A folder that holds only its CLAUDE.md is not said to be not empty.
			if strings.Contains(out, "not empty") {
				t.Errorf("a folder with only its CLAUDE.md is said to be not empty:\n%s", out)
			}
			if c.recorded == entryplace.ClaudeMDKept && strings.Count(out, "Kept your CLAUDE.md; the entry runs without nestbox's text.\n") != 1 {
				t.Errorf("no one line saying the entry runs without nestbox's text:\n%s", out)
			}
			if got := m.entryRecord(); got.ClaudeMD != c.recorded {
				t.Errorf("recorded %+v, want claude_md %q", got, c.recorded)
			}
			// A rerun asks nothing and leaves the file, even answered otherwise.
			m.answering("y")
			if c.recorded == entryplace.ClaudeMDOverwritten {
				m.answering("n")
			}
			m.mustRun()
			if strings.Contains(m.out.String(), "[y/N]") {
				t.Errorf("the rerun asked again:\n%s", m.out)
			}
			if got := readText(t, filepath.Join(dir, "CLAUDE.md")); got != c.want {
				t.Errorf("after the rerun CLAUDE.md is %q, want %q", got, c.want)
			}
		})
	}
}

func TestPlacesInstallWouldBreakAreRefusedWithTheReasonBeforeAnyStep(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	outer := place(t, map[string]string{"listed/sub/x": "x"})
	listed := filepath.Join(outer, "listed")
	locked := place(t, nil)
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(place(t, map[string]string{"f": "x"}), "f")
	for _, c := range []struct {
		name, entry, want string
	}{
		{"inside the data location", filepath.Join(m.lay.Data, "e"), "data location"},
		{"the data location", m.lay.Data, "data location"},
		{"containing the data location", filepath.Dir(m.lay.Data), "data location"},
		{"a listed folder", listed, "listed folder"},
		{"inside a listed folder", filepath.Join(listed, "sub"), "listed folder"},
		{"containing a listed folder", outer, "listed folder"},
		{"a folder that cannot be written", locked, "cannot create or write"},
		{"a folder that cannot be created", filepath.Join(locked, "e"), "cannot create or write"},
		// Nothing can be created under a file, whoever runs install, root
		// included, so these hold where the modes above do not.
		{"a folder that cannot be created under a file", filepath.Join(file, "e"), "cannot create or write"},
		{"a folder that cannot be created deeper under a file", filepath.Join(file, "a", "e"), "cannot create or write"},
		{"a file", file, "not a folder"},
	} {
		if c.entry == locked || filepath.Dir(c.entry) == locked {
			if os.Geteuid() == 0 {
				t.Logf("%s: skipped, running as root, which writes a folder of mode 0500 all the same", c.name)
				continue
			}
		}
		cfg := m.cfg
		cfg.Entry = c.entry
		cfg.Listed = []string{listed, m.home}
		_, err := Run(context.Background(), cfg)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want a refusal with %q", c.name, err, c.want)
		}
		if hostswitch.FileExists(m.lay.Data) {
			t.Fatalf("%s: a step ran before the refusal: the data location exists", c.name)
		}
	}
	// Inside the listed home directory is accepted.
	cfg := m.cfg
	cfg.Entry = filepath.Join(m.home, "my-entry")
	cfg.Listed = []string{listed, m.home}
	if _, err := Run(context.Background(), cfg); err != nil {
		t.Fatalf("a place inside the listed home directory was refused: %v", err)
	}
}

// t.Chdir: not parallel.
func TestARelativeEntryIsTakenFromTheCurrentFolderAndRecordedWhole(t *testing.T) {
	m := newHost(t, layout.Linux)
	cwd := place(t, nil)
	t.Chdir(cwd)
	m.withEntry("relative/entry")
	m.mustRun()
	want := filepath.Join(cwd, "relative", "entry")
	if got := m.entryRecord(); got.Path != want || !got.Created {
		t.Fatalf("recorded %+v, want %s created", got, want)
	}
}

//gate:slow four installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARerunKeepsTheRecordedPlaceAndRefusesAnother(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	dir := place(t, nil)
	m.withEntry(dir)
	m.mustRun()
	// Without --entry: the recorded place stays, whatever the layout's default.
	m.cfg.Entry = ""
	m.mustRun()
	if got := m.entryRecord(); got.Path != dir || hostswitch.FileExists(m.lay.DefaultEntry()) {
		t.Fatalf("a rerun without --entry moved the place: %+v", got)
	}
	// The same place again is fine.
	m.cfg.Entry = dir + "/"
	m.mustRun()
	// Another place stops with the way to change it.
	m.cfg.Entry = place(t, nil) + " (2)"
	err := m.run()
	if want := "nestbox install --entry " + strings.TrimSuffix(m.cfg.Entry, " (2)") + `\ \(2\)'`; err != nil && !strings.Contains(err.Error(), want) {
		t.Errorf("%v does not say %s", err, want)
	}
	if err == nil || !strings.Contains(err.Error(), "nestbox uninstall") || !strings.Contains(err.Error(), dir) {
		t.Fatalf("got %v, want a refusal naming the place and nestbox uninstall", err)
	}
	if got := m.entryRecord(); got.Path != dir {
		t.Fatalf("the refused rerun changed the record: %+v", got)
	}
}

//gate:slow three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallMadeBeforeThePlaceWasRecordedIsAtTheDefaultPlace(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.dropRows(entryplace.RowEntryDir)
	if _, ok, err := entryplace.Recorded(m.lay, 1); ok || err != nil {
		t.Fatalf("still recorded: %v %v", ok, err)
	}
	m.cfg.Entry = place(t, nil)
	if err := m.run(); err == nil || !strings.Contains(err.Error(), m.lay.DefaultEntry()) {
		t.Fatalf("got %v, want a refusal naming the default place", err)
	}
	m.cfg.Entry = ""
	m.mustRun()
	if got := m.entryRecord(); got.Path != m.lay.DefaultEntry() || !got.Created {
		t.Fatalf("the rerun recorded %+v, want the default place, created by nestbox", got)
	}
}

func (m *host) openDB() *store.DB {
	m.t.Helper()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		m.t.Fatal(err)
	}
	return db
}

func (m *host) dropRows(names ...string) {
	m.t.Helper()
	db := m.openDB()
	defer db.Close()
	if err := (records.Table{DB: db, Clk: m.clk}).Delete(context.Background(), names...); err != nil {
		m.t.Fatal(err)
	}
}

//gate:slow two installs and two uninstalls in one test; the time follows the host's load
func TestUninstallClearsThePlaceAndTakesBackTheTrustWrittenThere(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	dir := place(t, nil)
	m.withEntry(dir)
	m.mustRun()
	real, _ := filepath.EvalSymlinks(dir)
	if out, err := m.uninstall(config.UninstallOptions{}, "y"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if m.trusted(real) {
		t.Error("the trust written for the given place is still there")
	}
	if _, ok, _ := entryplace.Recorded(m.lay, 1); ok {
		t.Fatal("the place is still recorded after uninstall")
	}
	if !hostswitch.FileExists(dir) {
		t.Error("uninstall without --purge removed the entry folder")
	}
	// The next install may give another place.
	other := place(t, nil)
	m.cfg.Entry = other
	m.mustRun()
	if got := m.entryRecord(); got.Path != other {
		t.Fatalf("recorded %+v, want %s", got, other)
	}
}

//gate:slow five installs and uninstalls in one test; the time follows the host's load
func TestPurgeDeletesTheFolderOnlyIfNestboxCreatedItElseWhatNestboxPutThere(t *testing.T) {
	t.Parallel()
	// Created by nestbox: the folder goes.
	m := newHost(t, layout.Linux)
	created := filepath.Join(place(t, nil), "entry")
	m.withEntry(created)
	m.mustRun()
	if out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y"); err != nil {
		t.Fatalf("uninstall --purge: %v\n%s", err, out)
	}
	if hostswitch.FileExists(created) || hostswitch.FileExists(m.lay.Data) {
		t.Fatal("the folder nestbox created or the data location is still there")
	}

	for _, c := range []struct {
		name      string
		files     map[string]string
		answer    string
		claudeMD  bool // CLAUDE.md is left
		settingsF bool // .claude/settings.json is left
	}{
		// The warden wrote the CLAUDE.md and a confirmed write the settings file.
		{"nestbox wrote both", map[string]string{"notes.txt": "mine\n"}, "", false, true},
		// The user's CLAUDE.md, kept on no, and the user's settings file.
		{"the user's files", map[string]string{"notes.txt": "mine\n", "CLAUDE.md": "mine\n", ".claude/settings.json": "{}\n"}, "n", true, true},
		// Overwritten on yes: it holds nestbox's text, so it goes.
		{"overwritten on yes", map[string]string{"notes.txt": "mine\n", "CLAUDE.md": "mine\n"}, "y", false, true},
	} {
		m := newHost(t, layout.Linux)
		dir := place(t, c.files)
		m.withEntry(dir)
		m.answering(c.answer)
		m.mustRun()
		for name, content := range map[string]string{"CLAUDE.md": testEntryText, ".claude/settings.json": "{\"x\":1}\n"} {
			if p := filepath.Join(dir, name); !hostswitch.FileExists(p) { // as the warden and a confirmed write would
				os.MkdirAll(filepath.Dir(p), 0o700)
				os.WriteFile(p, []byte(content), 0o600)
			}
		}
		out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
		if err != nil {
			t.Fatalf("%s: uninstall --purge: %v\n%s", c.name, err, out)
		}
		if !strings.Contains(out, "\nKept: the entry folder ") || !strings.Contains(out, " (not created by nestbox), the folders' trust, Claude Code settings.\n") {
			t.Errorf("%s: the statement does not say the folder is kept:\n%s", c.name, out)
		}
		if !hostswitch.FileExists(filepath.Join(dir, "notes.txt")) || hostswitch.FileExists(m.lay.Data) {
			t.Errorf("%s: the user's file went or the data location stayed:\n%s", c.name, out)
		}
		if got := hostswitch.FileExists(filepath.Join(dir, "CLAUDE.md")); got != c.claudeMD {
			t.Errorf("%s: CLAUDE.md left %v, want %v", c.name, got, c.claudeMD)
		}
		if got := hostswitch.FileExists(filepath.Join(dir, ".claude", "settings.json")); got != c.settingsF {
			t.Errorf("%s: .claude/settings.json left %v, want %v", c.name, got, c.settingsF)
		}
		if !c.settingsF && hostswitch.FileExists(filepath.Join(dir, ".claude")) {
			t.Errorf("%s: the emptied .claude folder is left", c.name)
		}
	}
}

// The records are gone with a lost database until the switch has put a copy
// in its place: the entry stays where it was, not at the default.
func TestAnEntryOfALostDatabaseKeepsItsPlace(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	place := filepath.Join(m.home, "my-entry")
	m.cfg.Entry = place
	m.mustRun()
	m.cfg.Entry = ""
	kept, err := os.ReadFile(m.lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(m.lay.DB() + side)
	}
	m.warden.version, m.cfg.Version = "1.0.0", "1.1.0"
	takes := m.warden.begin
	m.warden.begin = func() *api.Error {
		if err := os.WriteFile(m.lay.DB(), kept, 0o600); err != nil {
			t.Error(err)
		}
		return takes()
	}
	m.mustRun()
	if p, ok, err := entryplace.Recorded(m.lay, m.cfg.Reader); err != nil || !ok || p.Path != place {
		t.Errorf("the entry is recorded at %+v, %v, %v", p, ok, err)
	}
	if hostswitch.FileExists(m.lay.DefaultEntry()) {
		t.Error("an entry was made at the default place")
	}
}

// A folder of the user's at the default place, there before the first install, is
// taken as one given by --entry: it is asked about, and a purge leaves what is
// theirs.
//
//gate:slow installs in every case, each recording its steps
func TestAFolderOfTheUsersAtTheDefaultPlaceStaysTheirs(t *testing.T) {
	t.Parallel()
	const earlier = "nestbox's text of an earlier version"
	for name, c := range map[string]struct {
		files   map[string]string
		asked   bool
		created bool
		made    bool
		stays   []string
	}{
		"their files":                       {map[string]string{"notes.md": "mine", ".claude/settings.json": "{}"}, false, false, false, []string{"notes.md", ".claude/settings.json"}},
		"their CLAUDE.md":                   {map[string]string{"CLAUDE.md": "mine"}, true, false, false, []string{"CLAUDE.md"}},
		"empty":                             {nil, false, true, true, nil},
		"nestbox's text and no more":        {map[string]string{"CLAUDE.md": testEntryText}, false, true, true, nil},
		"the text of an earlier version":    {map[string]string{"CLAUDE.md": earlier}, false, true, true, nil},
		"nestbox's text and settings":       {map[string]string{"CLAUDE.md": earlier, ".claude/settings.json": "{}"}, false, true, true, nil},
		"nestbox's text beside their files": {map[string]string{"CLAUDE.md": earlier, "notes.md": "mine"}, false, true, false, []string{"notes.md"}},
		"both beside their files": {map[string]string{"CLAUDE.md": earlier, "notes.md": "mine", ".claude/settings.json": "{}"}, false, true, false,
			[]string{"notes.md", ".claude/settings.json"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, layout.Linux)
			m.cfg.EntryText = []byte(testEntryText)
			m.cfg.OwnText = func(b []byte) bool { return string(b) == testEntryText || string(b) == earlier }
			m.fillEntry(c.files)
			m.answering("n")
			m.mustRun()
			if asked := strings.Contains(m.out.String(), "Overwrite "); asked != c.asked {
				t.Errorf("asked %v\n%s", asked, m.out)
			}
			if p := m.entryRecord(); p.Created != c.created || p.Made != c.made {
				t.Errorf("recorded as %+v", p)
			}
			m.wardenWritesText()
			m.wantPurge(len(c.stays) > 0, c.stays...)
		})
	}
}

// fillEntry makes the folder at the default place with files in it.
func (m *host) fillEntry(files map[string]string) {
	m.t.Helper()
	claude := filepath.Join(m.lay.DefaultEntry(), ".claude")
	if err := os.MkdirAll(claude, 0o700); err != nil {
		m.t.Fatal(err)
	}
	for name, text := range files {
		m.write(filepath.Join(m.lay.DefaultEntry(), name), text)
	}
	_ = os.Remove(claude) // unless it is used
}

// wardenWritesText puts nestbox's text into the entry where no CLAUDE.md is.
func (m *host) wardenWritesText() {
	if p := filepath.Join(m.lay.DefaultEntry(), "CLAUDE.md"); !hostswitch.FileExists(p) {
		m.write(p, testEntryText)
	}
}

// wantPurge runs uninstall --purge: the folder at the default place stays or goes,
// and of what is in it what stays names, but no text of nestbox's own.
func (m *host) wantPurge(folder bool, stays ...string) {
	m.t.Helper()
	out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
	if err != nil || hostswitch.FileExists(m.lay.Data) || hostswitch.FileExists(m.lay.DefaultEntry()) != folder || strings.Contains(out, "Kept: the entry folder") != folder {
		m.t.Errorf("%v, the entry's folder is there: %v, want %v\n%s", err, hostswitch.FileExists(m.lay.DefaultEntry()), folder, out)
	}
	for _, f := range stays {
		if !hostswitch.FileExists(filepath.Join(m.lay.DefaultEntry(), f)) {
			m.t.Errorf("%s is gone", f)
		}
	}
	if p := ".claude/settings.json"; !slices.Contains(stays, p) && hostswitch.FileExists(filepath.Join(m.lay.DefaultEntry(), p)) {
		m.t.Errorf("%s stays", p)
	}
	if m.cfg.IsOwnText([]byte(readIfThere(filepath.Join(m.lay.DefaultEntry(), "CLAUDE.md")))) {
		m.t.Error("nestbox's own text stays")
	}
}

func readIfThere(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// A record of an earlier version calls a folder at the default place nestbox's
// whatever was in it, and one older still names no place. A purge then goes by
// what is in the folder, and so does an install that makes up for the record.
//
//gate:slow installs in every case, each recording its steps
func TestAFolderAtTheDefaultPlaceOfAnEarlierInstallIsJudgedByWhatIsInIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		files map[string]string
		stays []string
	}{
		"empty":                             {nil, nil},
		"nestbox's text alone":              {map[string]string{"CLAUDE.md": testEntryText}, nil},
		"nestbox's text beside their files": {map[string]string{"CLAUDE.md": testEntryText, "notes.md": "mine"}, []string{"notes.md"}},
		"nestbox's text and settings":       {map[string]string{"CLAUDE.md": testEntryText, ".claude/settings.json": "{}", ".DS_Store": "x", ".claude/.DS_Store": "x"}, nil},
		"both beside their files": {map[string]string{"CLAUDE.md": testEntryText, ".claude/settings.json": "{}", ".claude/notes.md": "mine"},
			[]string{".claude/notes.md", ".claude/settings.json"}},
		"settings without the text": {map[string]string{".claude/settings.json": "{}"}, []string{".claude/settings.json"}},
		"settings beside their own text": {map[string]string{"CLAUDE.md": "mine", ".claude/settings.json": "{}"},
			[]string{"CLAUDE.md", ".claude/settings.json"}},
		"their own text": {map[string]string{"CLAUDE.md": "mine", "notes.md": "mine"}, []string{"CLAUDE.md", "notes.md"}},
		"no text":        {map[string]string{"notes.md": "mine"}, []string{"notes.md"}},
	} {
		for _, record := range []string{"earlier", "none", "none, installed again"} {
			t.Run(name+", record: "+record, func(t *testing.T) {
				t.Parallel()
				m := newHost(t, layout.Linux)
				m.cfg.EntryText = []byte(testEntryText)
				m.mustRun()
				m.fillEntry(c.files)
				m.dropRows(entryplace.RowEntryDir)
				if record == "earlier" {
					m.record(entryplace.RowEntryDir, `{"path":"`+m.lay.DefaultEntry()+`","created":true}`)
				}
				if record == "none, installed again" {
					m.answering("y")
					m.mustRun()
					if strings.Contains(m.out.String(), "Overwrite ") || strings.Contains(m.warn.String(), "is not empty") {
						t.Errorf("a rerun asks about the entry in use:\n%s%s", m.out, m.warn)
					}
				}
				m.wantPurge(len(c.stays) > 0, c.stays...)
			})
		}
	}
}
