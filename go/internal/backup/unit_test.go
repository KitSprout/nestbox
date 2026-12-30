package backup

import (
	"context"
	"errors"
	"maps"
	"nestbox/internal/textfmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/layout"
	"nestbox/internal/settings"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func testLayout(t *testing.T) layout.Layout {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "nbbak")
	if err != nil {
		t.Fatal(err)
	}
	home, _ = filepath.EvalSymlinks(home)
	t.Cleanup(func() { os.RemoveAll(home) })
	l, err := layout.New(layout.Linux, home, func(k string) string {
		if k == "XDG_DATA_HOME" {
			return filepath.Join(home, "d")
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mkdest(t *testing.T, l layout.Layout) string {
	t.Helper()
	d := filepath.Join(l.Home, "dest")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func opts(d string, at time.Time) runOptions {
	return runOptions{Destination: d, Host: "box", Names: []string{"box"}, KeepCount: 14, KeepAge: 2160 * time.Hour, Now: at}
}

func TestARunCopiesOnlyChangedFilesAndItsManifestNamesEveryFileWithItsHash(t *testing.T) {
	l := testLayout(t)
	d := mkdest(t, l)
	a, b := filepath.Join(l.ConfigDir, "projects", "p", "a.jsonl"), filepath.Join(l.ConfigDir, "projects", "p", "b.jsonl")
	put(t, a, "one\n")
	put(t, b, "two\n")
	files := []file{{Rel: relName(l, a), Path: a}, {Rel: relName(l, b), Path: b}}
	r1, err := makeRun(context.Background(), opts(d, t0), files)
	if err != nil || r1.Copied != 2 || r1.Files != 2 || r1.ManifestSHA256 == "" {
		t.Fatalf("first run: %+v %v", r1, err)
	}
	put(t, b, "two and more\n")
	r2, err := makeRun(context.Background(), opts(d, t0.Add(time.Hour)), files)
	if err != nil || r2.Copied != 1 || r2.Files != 2 {
		t.Fatalf("second run: %+v %v", r2, err)
	}
	m, err := readManifest(d, r2.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range m.Files {
		want := r2.Dir
		if strings.HasSuffix(e.Rel, "a.jsonl") {
			want = r1.Dir
		}
		if e.Run != want || len(e.SHA256) != 64 {
			t.Fatalf("entry %+v, want its copy in %s", e, want)
		}
	}
}

func TestAMissingDestinationIsUnusableAndNotCreated(t *testing.T) {
	l := testLayout(t)
	d := filepath.Join(l.Home, "share")
	_, err := makeRun(context.Background(), opts(d, t0), nil)
	if !errors.Is(err, errUnusable) {
		t.Fatalf("error %v", err)
	}
	if _, err := os.Stat(d); err == nil {
		t.Fatal("the destination was created")
	}
}

func TestAFileChangedDuringItsCopyIsCopiedAgain(t *testing.T) {
	l := testLayout(t)
	d := mkdest(t, l)
	a := filepath.Join(l.ConfigDir, "projects", "p", "a.jsonl")
	put(t, a, "one\n")
	o := opts(d, t0)
	o.afterRead = func(p string, attempt int) {
		if attempt == 1 {
			put(t, p, "one two\n")
			_ = os.Chtimes(p, t0.Add(time.Minute), t0.Add(time.Minute))
		}
	}
	r, err := makeRun(context.Background(), o, []file{{Rel: relName(l, a), Path: a}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(copyPathOf(d, r.Dir, relName(l, a)))
	if string(b) != "one two\n" {
		t.Fatalf("copy %q", b)
	}
}

func TestARunIsDeletedOnlyWhenBeyondBothTheCountAndTheAge(t *testing.T) {
	o := runOptions{KeepCount: 2, KeepAge: 48 * time.Hour, Now: t0}
	cases := []struct {
		i    int
		age  time.Duration
		keep bool
	}{
		{0, 1000 * time.Hour, true}, // the newest always
		{1, 1000 * time.Hour, true}, // among the newest two
		{5, time.Hour, true},        // young
		{5, 49 * time.Hour, false},  // beyond both
	}
	for _, c := range cases {
		if got := o.keeps(c.i, t0.Add(-c.age)); got != c.keep {
			t.Errorf("run %d aged %s: keep %v, want %v", c.i, c.age, got, c.keep)
		}
	}
}

func TestRetentionKeepsADamagedRunAndRemovesAnUnfinishedOne(t *testing.T) {
	l := testLayout(t)
	d := mkdest(t, l)
	a := filepath.Join(l.ConfigDir, "projects", "p", "a.jsonl")
	put(t, a, "one\n")
	files := []file{{Rel: relName(l, a), Path: a}}
	o := opts(d, t0)
	o.KeepCount, o.KeepAge = 1, time.Hour
	old, _ := makeRun(context.Background(), o, files)
	damaged := filepath.Join(d, "box", "20261130T000000Z")
	put(t, filepath.Join(damaged, manifestName), "{not json")
	unfinished := filepath.Join(d, "box", "20261130T010000Z")
	put(t, filepath.Join(unfinished, "x"), "partial")
	put(t, a, "changed\n")
	o.Now = t0.Add(48 * time.Hour)
	r, err := makeRun(context.Background(), o, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Retention.Damaged) != 1 || r.Retention.Damaged[0].Run != "box/20261130T000000Z" {
		t.Fatalf("damaged: %+v", r.Retention.Damaged)
	}
	if _, err := os.Stat(damaged); err != nil {
		t.Fatal("the damaged run was removed")
	}
	for _, gone := range []string{unfinished, filepath.Join(d, filepath.FromSlash(old.Dir))} {
		if _, err := os.Stat(gone); err == nil {
			t.Fatalf("%s was kept", gone)
		}
	}
}

func TestTheBackupSetHoldsTranscriptsAndMemoryButNoLoginOrSecretsOrExcludedFolders(t *testing.T) {
	l := testLayout(t)
	web, other := filepath.Join(l.Home, "web"), filepath.Join(l.Home, "other")
	proj := l.ClaudeProjectDir(web)
	put(t, filepath.Join(proj, "c1.jsonl"), "x")
	put(t, filepath.Join(proj, "c1", "subagents", "s.jsonl"), "x")
	put(t, filepath.Join(proj, "memory", "MEMORY.md"), "m")
	put(t, l.ClaudeProjectDir(web)+worktreeMark+"wt/c2.jsonl", "x")
	put(t, filepath.Join(l.ClaudeProjectDir(other), "o.jsonl"), "x")
	put(t, filepath.Join(l.ConfigDir, credentialsName), "secret")
	put(t, filepath.Join(l.Secrets(), "login-backup.json"), "secret")
	// A shared settings file pointing outside the folder is not followed.
	put(t, filepath.Join(web, ".claude", "settings.json"), `{"autoMemoryDirectory":"`+filepath.Join(l.Home, "elsewhere")+`"}`)
	put(t, filepath.Join(l.Home, "elsewhere", "m.md"), "no")
	set := backupSet(l, []folder{{Short: "web", Path: web}, {Short: "other", Path: other, Exclude: true}},
		[]sessionRef{{Folder: "x", Transcript: filepath.Join(l.ConfigDir, credentialsName)},
			{Folder: "other", Transcript: filepath.Join(l.ClaudeProjectDir(other), "o.jsonl")}})
	var rels []string
	for _, f := range set {
		rels = append(rels, f.Rel)
	}
	got := strings.Join(rels, " ")
	for _, want := range []string{"c1.jsonl", "subagents/s.jsonl", "memory/MEMORY.md", "wt/c2.jsonl"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	for _, not := range []string{"o.jsonl", credentialsName, "login-backup", "elsewhere"} {
		if strings.Contains(got, not) {
			t.Errorf("%s is in the set: %s", not, got)
		}
	}
}

// A folder is its path, whatever name it had and however the path is written.
func TestTheFolderThatIsAtAPathDecidesForAllThatWereThere(t *testing.T) {
	l := testLayout(t)
	at, link := filepath.Join(l.Home, "web"), filepath.Join(l.Home, "link")
	must(t, os.MkdirAll(at, 0o700))
	must(t, os.Symlink(at, link))
	was := func(short, path string, exclude bool) folder {
		return folder{Short: short, Path: path, Exclude: exclude, Removed: true}
	}
	is := func(short, path string, exclude bool) folder {
		return folder{Short: short, Path: path, Exclude: exclude}
	}
	for name, c := range map[string]struct {
		folders []folder
		want    string
	}{
		"listed, before it one excluded": {[]folder{was("a", at, true), is("b", at, false)}, ""},
		"listed and excluded":            {[]folder{was("a", at, false), is("b", at, true)}, "a b"},
		"by a link":                      {[]folder{was("a", link, false), is("b", at, true)}, "a b"},
		"two listed, one now a link":     {[]folder{is("a", link, true), is("b", at, false)}, "a"},
		"none listed, the last excluded": {[]folder{was("a", at, false), was("b", at, true)}, "a b"},
		"none listed, the last not":      {[]folder{was("a", at, true), was("b", at, false)}, ""},
		"another path":                   {[]folder{was("a", filepath.Join(l.Home, "gone"), true), is("b", at, false)}, "a"},
	} {
		if got := strings.Join(slices.Sorted(maps.Keys(leftOut(c.folders))), " "); got != c.want {
			t.Errorf("%s: left out %q, want %q", name, got, c.want)
		}
	}
}

// backedUp makes one run of a session's transcript and returns the
// destination, the transcript and its selection.
func backedUp(t *testing.T, l layout.Layout) (string, string, selection) {
	t.Helper()
	d := mkdest(t, l)
	tr := filepath.Join(l.ClaudeProjectDir(filepath.Join(l.Home, "web")), "c1.jsonl")
	put(t, tr, "original\n")
	if _, err := makeRun(context.Background(), opts(d, t0), []file{{Rel: relName(l, tr), Path: tr}}); err != nil {
		t.Fatal(err)
	}
	return d, tr, selection{Locals: []string{"c1"}}
}

func TestARestoreRenamesTheFileInTheWayAndWritesTheBackedUpCopy(t *testing.T) {
	l := testLayout(t)
	d, tr, sel := backedUp(t, l)
	put(t, tr, "newer\n")
	p, err := makePlan(l, d, []string{"box"}, sel, "")
	if err != nil || len(p.Items) != 1 || !p.Items[0].Exists || p.Items[0].Same {
		t.Fatalf("plan %+v %v", p, err)
	}
	out, err := applyRestore(context.Background(), l, d, "", p.Items, stampOf(t0), nil)
	if err != nil || len(out.Written) != 1 || len(out.Renamed) != 1 {
		t.Fatalf("outcome %+v %v", out, err)
	}
	if b, _ := os.ReadFile(tr); string(b) != "original\n" {
		t.Fatalf("restored %q", b)
	}
	kept := tr + preRestore + "20261201T090000Z"
	if b, _ := os.ReadFile(kept); string(b) != "newer\n" {
		t.Fatalf("kept %q", b)
	}
}

func TestARestoreToAnotherPlaceLeavesTheOriginalFilesUnchanged(t *testing.T) {
	l := testLayout(t)
	d, tr, sel := backedUp(t, l)
	put(t, tr, "newer\n")
	to := filepath.Join(l.Home, "restored")
	p, err := makePlan(l, d, []string{"box"}, sel, to)
	if err != nil || len(p.Items) != 1 {
		t.Fatalf("plan %+v %v", p, err)
	}
	if _, err := applyRestore(context.Background(), l, d, to, p.Items, stampOf(t0), nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(tr); string(b) != "newer\n" {
		t.Fatalf("the original changed: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(to, filepath.FromSlash(relName(l, tr)))); string(b) != "original\n" {
		t.Fatalf("restored %q", b)
	}
}

func TestARestoreRefusesAPlaceInTheDestinationOrDataLocationOrThroughALink(t *testing.T) {
	l := testLayout(t)
	d, _, sel := backedUp(t, l)
	for _, to := range []string{filepath.Join(d, "x"), filepath.Join(l.Data, "x"), l.Home, "relative"} {
		if _, err := makePlan(l, d, []string{"box"}, sel, to); err == nil {
			t.Errorf("--to %s was accepted", to)
		}
	}
	to := filepath.Join(l.Home, "to")
	if err := os.MkdirAll(to, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(l.Home, filepath.Join(to, "projects")); err != nil {
		t.Fatal(err)
	}
	if _, err := makePlan(l, d, []string{"box"}, sel, to); !errors.Is(err, errLink) {
		t.Fatalf("a link below --to: %v", err)
	}
}

func TestARestoreWithADamagedCopyWritesNothing(t *testing.T) {
	l := testLayout(t)
	d, tr, sel := backedUp(t, l)
	p, err := makePlan(l, d, []string{"box"}, sel, "")
	if err != nil {
		t.Fatal(err)
	}
	put(t, copyPathOf(d, p.Items[0].Run, p.Items[0].Rel), "tampered\n")
	put(t, tr, "current\n")
	var me *mismatchError
	if _, err := applyRestore(context.Background(), l, d, "", p.Items, stampOf(t0), nil); !errors.As(err, &me) {
		t.Fatalf("error %v", err)
	}
	if b, _ := os.ReadFile(tr); string(b) != "current\n" {
		t.Fatalf("written: %q", b)
	}
}

func TestTheScheduleIsDueOnceADayAndCatchesUp(t *testing.T) {
	now := time.Date(2026, 12, 2, 4, 0, 0, 0, time.UTC)
	isDue := func(last time.Time) bool {
		due, next := daily(3*60+30).Due(time.Time{}, last, now, time.UTC)
		if !next.Equal(time.Date(2026, 12, 3, 3, 30, 0, 0, time.UTC)) {
			t.Errorf("next %s", next)
		}
		return !due.IsZero()
	}
	if !isDue(time.Time{}) || isDue(now.Add(-10*time.Minute)) || !isDue(now.Add(-25*time.Hour)) {
		t.Fatal("due")
	}
	for _, at := range []string{"3:30", "+3:30", "03:+5", "24:00"} {
		if _, err := settings.ParseText(keySchedule, at); err == nil {
			t.Errorf("%s was taken", at)
		}
	}
}

func TestTheBackupStateIsLabelValueLinesWithTimesWithTheirYearAndDurationsInDays(t *testing.T) {
	at := time.Date(2026, 12, 17, 3, 30, 0, 0, time.UTC)
	text := stateLines(StateReply{Destination: "/h/u/backups", Schedule: "03:30", KeepCount: 14, KeepAge: "2160h", Next: at}, "/h/u")
	local := at.Local().Format("2006-01-02 15:04")
	want := "Destination:  ~/backups\nSchedule:     daily at 03:30\nKeeps:        the newest 14 runs and any younger than 90d\n" +
		"Next run:     " + local + "\nLast run:     -\n"
	if text != want {
		t.Errorf("got\n%s\nwant\n%s", text, want)
	}
	text = stateLines(StateReply{Destination: "/d", Schedule: "03:30", KeepCount: 14, KeepAge: "2160h",
		Last: &runRecord{At: at, Trigger: "request", Destination: "/d", Result: resultOK, Files: 1, Copied: 1, Bytes: 46, RunDir: "m/20261217T033000Z"}}, "/h/u")
	if !strings.Contains(text, "Last run:     "+local+": backup 20261217T033000Z is in /d/m: 1 file, 1 copied (46 B).\n") {
		t.Errorf("the last run:\n%s", text)
	}
}

func TestABackupRunIsOneLineThatSaysWhereTheBackupIs(t *testing.T) {
	got := runText(runRecord{Destination: "/h/u/backups", Result: resultOK, Files: 3, Copied: 1, Bytes: 2048, RunDir: "studio/20261216T140026Z"}, "/h/u")
	if want := "Backup 20261216T140026Z is in ~/backups/studio: 3 files, 1 copied (2.0 KB)."; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// With no destination the state names the key that sets it in words, not
// in parentheses.
func TestTheStateWithNoDestinationNamesTheKeyInWords(t *testing.T) {
	rows := stateRows(StateReply{}, "/home/u")
	if len(rows) != 1 || rows[0][1] != "not set in backup.destination; nothing is backed up" {
		t.Errorf("rows %v", rows)
	}
}

func stateLines(r StateReply, home string) string {
	var b strings.Builder
	textfmt.New(&b, textfmt.Plain, 0).Fields(stateRows(r, home))
	return b.String()
}

// A restore cut off once a file has its second name, and one cut off where the file
// was renamed, leave it as it was.
func TestWhatWasNotYetReplacedIsAsBeforeAfterACut(t *testing.T) {
	for name, keep := range map[string]func(from, to string) error{"both names": os.Link, "renamed": os.Rename} {
		l := testLayout(t)
		d, tr, sel := backedUp(t, l)
		put(t, tr, "newer\n")
		p, err := makePlan(l, d, []string{"box"}, sel, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := keep(tr, tr+stampOf(t0)); err != nil {
			t.Fatal(err)
		}
		out := standing(p.Items, stampOf(t0))
		b, _ := os.ReadFile(tr)
		if _, err := os.Lstat(tr + stampOf(t0)); err == nil || string(b) != "newer\n" || len(out.Written)+len(out.Renamed) > 0 {
			t.Errorf("%s: %q, %+v", name, b, out)
		}
	}
}

// A file is known again by its size and its time, each.
func TestAFileOfAnotherSizeOrTimeIsAnotherOne(t *testing.T) {
	l := testLayout(t)
	d, tr, sel := backedUp(t, l)
	put(t, tr, "newer\n")
	at := t0.Add(-time.Hour)
	set := func(text string, at time.Time) {
		put(t, tr, text)
		if err := os.Chtimes(tr, at, at); err != nil {
			t.Fatal(err)
		}
	}
	set("newer\n", at)
	p, err := makePlan(l, d, []string{"box"}, sel, "")
	if err != nil || !p.Items[0].asPlanned() {
		t.Fatalf("%+v %v", p, err)
	}
	if set("newest\n", at); p.Items[0].asPlanned() {
		t.Error("another size")
	}
	if set("NEWER\n", at.Add(time.Second)); p.Items[0].asPlanned() {
		t.Error("another time")
	}
}

// Folders made for files that are then not written go again; others stay.
func TestARestoreThatFailsLeavesNoFolders(t *testing.T) {
	l := testLayout(t)
	d, tr, sel := backedUp(t, l)
	if err := os.RemoveAll(filepath.Join(l.ConfigDir, "projects")); err != nil {
		t.Fatal(err)
	}
	p, err := makePlan(l, d, []string{"box"}, sel, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyRestore(context.Background(), l, d, "", p.Items, stampOf(t0), func(point string) {
		if point == "staged" {
			_ = os.Mkdir(tr, 0o700)
		}
	}); err == nil {
		t.Fatal("it was written")
	}
	_ = os.Remove(tr)
	if _, err := os.Lstat(filepath.Dir(tr)); err != nil {
		t.Error("a folder with something of another's in it was removed")
	}
	_ = os.RemoveAll(filepath.Join(l.ConfigDir, "projects"))
	put(t, filepath.Join(l.Home, "file"), "x")
	below := p.Items[0]
	below.Target = filepath.Join(l.Home, "file", "c1.jsonl")
	if _, err := applyRestore(context.Background(), l, d, "", append(p.Items, below), stampOf(t0), nil); err == nil {
		t.Fatal("it was written")
	}
	if _, err := os.Lstat(filepath.Join(l.ConfigDir, "projects")); err == nil {
		t.Error("the folders stay")
	}
}
