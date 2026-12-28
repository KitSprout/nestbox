package purging_test

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/setup/purging"
)

// TestMain gives the tests a temporary folder of their own: a true path is found by
// reading every folder above it, and the system's can hold thousands of entries.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("/tmp", "nbpurge")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Setenv("TMPDIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// beside is all that lies below home but for the data location: the content of
// each file, and where each link leads.
func beside(t *testing.T, home, data string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(home, func(p string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case p == data && e.IsDir():
			return fs.SkipDir
		case p == data:
		case e.Type()&fs.ModeSymlink != 0:
			out[p], err = os.Readlink(p)
		case e.IsDir():
			out[p] = "a folder"
		default:
			var b []byte
			b, err = os.ReadFile(p)
			out[p] = "a file: " + string(b)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Whatever a link is and wherever it leads, a purge deletes the data location and
// nothing beside it, and names the places outside that hold nestbox's data. Until
// its last part the database and the program can be reached, also by links.
func TestNothingGoesWhereALinkLeads(t *testing.T) {
	t.Parallel()
	// A step makes the link at, in the data location, with the text to. What lies
	// at the path from is moved first to the path into, both of them in the home.
	type step struct{ at, to, from, into string }
	for name, c := range map[string]struct {
		steps []step
		// says are the places named: the link, and where it leads to in the home.
		says map[string]string
	}{
		"no link": {},
		"the logs of services": {steps: []step{{"logs/services/extension", "HOME/place/one", "nestbox/logs/services/extension", "place/one"},
			{"logs/services/folder/web", "HOME/place/two", "nestbox/logs/services/folder/web", "place/two"}, {"logs/nests/web", "HOME/place/three", "nestbox/logs/nests/web", "place/three"}},
			says: map[string]string{"logs/services/extension": "place/one", "logs/services/folder/web": "place/two", "logs/nests/web": "place/three"}},
		"the older logs":                         {steps: []step{{"logs/nests", "HOME/place/nests", "nestbox/logs/nests", "place/nests"}}, says: map[string]string{"logs/nests": "place/nests"}},
		"to a place inside":                      {steps: []step{{"state", "store", "nestbox/state", "nestbox/store"}, {"versions", "v", "nestbox/versions", "nestbox/v"}, {"logs", "written", "nestbox/logs", "nestbox/written"}}},
		"the database by two links inside":       {steps: []step{{"second.db", "db/own.db", "nestbox/state/nestbox.db", "nestbox/db/own.db"}, {"state/nestbox.db", "../second.db", "", ""}}},
		"to the data location itself":            {steps: []step{{"logs", ".", "nestbox/logs", "place/logs"}}},
		"to nothing":                             {steps: []step{{"state/backups", "HOME/away/deep/backups", "nestbox/state/backups", "place/backups"}}, says: map[string]string{"state/backups": "away/deep/backups"}},
		"to itself":                              {steps: []step{{"state/nestbox.db", "nestbox.db", "nestbox/state/nestbox.db", "place/own.db"}}},
		"by another link":                        {steps: []step{{"../second", "HOME/place/logs", "nestbox/logs", "place/logs"}, {"logs", "HOME/second", "", ""}}, says: map[string]string{"logs": "place/logs"}},
		"relative":                               {steps: []step{{"state/nestbox.db", "../../place/own.db", "nestbox/state/nestbox.db", "place/own.db"}}, says: map[string]string{"state/nestbox.db": "place/own.db"}},
		"to the folder above":                    {steps: []step{{"logs", "..", "nestbox/logs", "place/logs"}}, says: map[string]string{"logs": "."}},
		"to a file":                              {steps: []step{{"logs", "HOME/place/photo.jpg", "nestbox/logs", "place/logs"}}, says: map[string]string{"logs": "place/photo.jpg"}},
		"the data location":                      {steps: []step{{"", "place/data", "nestbox", "place/data"}}, says: map[string]string{"": "place/data"}},
		"the database at the place of a folder":  {steps: []step{{"state", "HOME/place/state", "nestbox/state", "place/state"}, {"state/nestbox.db", "HOME/place/own.db", "place/state/nestbox.db", "place/own.db"}}, says: map[string]string{"state": "place/state", "state/nestbox.db": "place/own.db"}},
		"extensions":                             {steps: []step{{"extensions", "HOME/place/ext", "nestbox/extensions", "place/ext"}, {"extensions/project", "HOME/place", "", ""}}, says: map[string]string{"extensions": "place/ext"}},
		"an extension":                           {steps: []step{{"extensions/notes", "HOME/place/notes", "nestbox/extensions/notes", "place/notes"}}, says: map[string]string{"extensions/notes": "place/notes"}},
		"below an extension's folder":            {steps: []step{{"extensions/notes/data", "HOME/place/data", "nestbox/extensions/notes/data", "place/data"}}},
		"a settings file":                        {steps: []step{{"config/host.toml", "HOME/place/host.toml", "nestbox/config/host.toml", "place/host.toml"}}, says: map[string]string{"config/host.toml": "place/host.toml, settings"}},
		"the program":                            {steps: []step{{"versions/nestbox", "HOME/place/versions", "nestbox/versions/nestbox", "place/versions"}}, says: map[string]string{"versions/nestbox": "place/versions"}},
		"a folder and a file that are a user's":  {steps: []step{{"aside", "HOME/place", "", ""}, {"logs/keeper.jsonl", "HOME/place/photo.jpg", "", ""}}},
		"a copy of the database and one version": {steps: []step{{"state/backups/daily.db", "HOME/place/photo.jpg", "", ""}, {"versions/claude/2.1.347", "HOME/place/claude", "nestbox/versions/claude/2.1.347", "place/claude"}}, says: map[string]string{"versions/claude/2.1.347": "place/claude"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			lay := layout.Layout{Data: filepath.Join(home, "nestbox")}
			for p, text := range map[string]string{
				"nestbox/state/nestbox.db": "records", "nestbox/state/nestbox.db-wal": "log", "nestbox/versions/nestbox/1.0.0/nestbox": "program",
				"nestbox/extensions/notes/record.json": "{}", "nestbox/extensions/notes/data/x": "x", "nestbox/versions/claude/2.1.347/claude": "claude",
				"nestbox/config/host.toml": "", "nestbox/state/backups/daily-1.db": "copy", "nestbox/secrets/login-backup-1": "secret", "nestbox/logs/hooks/a": "",
				"nestbox/logs/services/extension/notes/service.log": "", "nestbox/logs/services/folder/web/service.log": "", "nestbox/logs/nests/web/debug.log": "",
				"nestbox/bin/x": "", "place/photo.jpg": "a photo", "place/state/nestbox.db.old": "a user's", "nestbox-entry/CLAUDE.md": "text",
			} {
				p = filepath.Join(home, p)
				if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(text), 0o600)); err != nil {
					t.Fatal(err)
				}
			}
			interpreter := filepath.Join(lay.Data, "extensions", "notes", "python")
			if err := errors.Join(os.Symlink(filepath.Join(home, "place", "photo.jpg"), interpreter), os.Symlink("../versions/nestbox/1.0.0/nestbox", lay.Bin())); err != nil {
				t.Fatal(err)
			}
			for _, s := range c.steps {
				if s.from != "" {
					into := filepath.Join(home, s.into)
					_ = os.Remove(filepath.Join(into, "nestbox.db.old"))
					_ = os.Remove(into)
					if err := errors.Join(os.MkdirAll(filepath.Dir(into), 0o700), os.Rename(filepath.Join(home, s.from), into)); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(strings.Replace(s.to, "HOME", home, 1), filepath.Join(lay.Data, s.at)); err != nil {
					t.Fatal(err)
				}
			}
			db, _ := filepath.EvalSymlinks(lay.DB()) // SQLite keeps the log beside the file itself
			was, records, log := beside(t, home, lay.Data), readable(lay.DB()), readable(db+"-wal")

			said := map[string]string{}
			for _, p := range purging.Places(lay) {
				link, _ := filepath.Rel(lay.Data, p.Link)
				to, _ := filepath.Rel(home, p.To)
				if p.Settings {
					to += ", settings"
				}
				said[strings.TrimPrefix(link, ".")] = to
			}
			if !maps.Equal(said, c.says) {
				t.Errorf("the places are %q, want %q", said, c.says)
			}
			linked := slices.ContainsFunc(c.steps, func(s step) bool {
				return slices.Contains([]string{"", "state", "state/nestbox.db", "state/backups"}, s.at)
			})
			if purging.Linked(lay) != linked {
				t.Errorf("the database or its copies are reached by a link: %v", !linked)
			}

			if err := purging.Contents(lay); err != nil {
				t.Error(err)
			}
			if readable(lay.DB()) != records || readable(db+"-wal") != log || !readable(lay.Bin()) {
				t.Errorf("before the last part the database can be read: %v, its log: %v, the program: %v", readable(lay.DB()), readable(db+"-wal"), readable(lay.Bin()))
			}
			_, err = os.Stat(lay.Extensions())
			if said[""] == "" && said["extensions"] == "" && !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the extensions are still there: %v", err)
			}
			if err := purging.Rest(lay); err != nil {
				t.Error(err)
			}
			if _, err := os.Lstat(lay.Data); err == nil {
				t.Error("the data location is still there")
			}
			if now := beside(t, home, lay.Data); !maps.Equal(now, was) {
				t.Errorf("beside it is %q\nwas %q", now, was)
			}
		})
	}
}

// macOS knows a folder by more than one path. A link that leads back into the data
// location by another one of them leads to no other place.
func TestAPlaceIsKnownByTheFolderAndNotByItsSpelling(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("a folder has one spelling here")
	}
	for name, spelled := range map[string]func(string) string{
		"the other form of a letter": func(p string) string { return strings.ReplaceAll(p, "\u00e9", "e\u0301") },
		"by the volume":              func(p string) string { return "/System/Volumes/Data" + p },
	} {
		home, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		lay := layout.Layout{Data: filepath.Join(home, "caf\u00e9", "nestbox")}
		store, extension := filepath.Join(lay.Data, "store"), filepath.Join(lay.Extension("notes"), "record.json")
		for _, p := range []string{filepath.Join(store, "nestbox.db"), filepath.Join(store, "nestbox.db-wal"), lay.NestboxExe("1.0.0"), extension} {
			if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte("x"), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := os.Stat(spelled(store)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := os.Symlink(spelled(store), filepath.Dir(lay.DB())); err != nil {
			t.Fatal(err)
		}
		if p := purging.Places(lay); len(p) != 0 {
			t.Errorf("%s: places outside: %+v", name, p)
		}
		if err := purging.Contents(lay); err != nil || !readable(lay.DB()) || !readable(lay.DB()+"-wal") || readable(extension) {
			t.Errorf("%s: %v, the database can be read: %v, its log: %v", name, err, readable(lay.DB()), readable(lay.DB()+"-wal"))
		}
		if err := purging.Rest(lay); err != nil || readable(store) {
			t.Error(name, err)
		}
		if _, err := os.Lstat(lay.Data); err == nil {
			t.Errorf("%s: the data location is still there", name)
		}
	}
}

func readable(p string) bool {
	_, err := os.ReadFile(p)
	return err == nil
}

// The database goes before the program, by which a purge that ends there is run
// again.
func TestADatabaseThatCannotGoKeepsTheProgram(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	for _, p := range []string{filepath.Join(lay.DB(), "in"), filepath.Join(filepath.Dir(lay.Bin()), "x"), lay.NestboxExe("1.0.0")} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(purging.Contents(lay), purging.Rest(lay)); err == nil || !readable(lay.NestboxExe("1.0.0")) {
		t.Errorf("%v, the program is there: %v", err, readable(lay.NestboxExe("1.0.0")))
	}
}

// Folders in the data location without rights of their own account are given them
// and go; one that a link leads to stays as it is, its mode too.
func TestFoldersWithoutRightsGo(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root needs no rights")
	}
	home := t.TempDir()
	lay := layout.Layout{Data: filepath.Join(home, "nestbox"), Home: home}
	place := filepath.Join(home, "place")
	deep := filepath.Join(lay.ExtensionData("notes"), "cache", "read-only")
	for _, dir := range []string{lay.DBBackups(), lay.Secrets(), lay.ClaudeVersions(), deep, filepath.Join(place, "in")} {
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "file"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.WriteFile(lay.DB(), nil, 0o600), os.Symlink(place, filepath.Join(filepath.Dir(deep), "link"))); err != nil {
		t.Fatal(err)
	}
	for dir, mode := range map[string]fs.FileMode{lay.DBBackups(): 0, lay.Secrets(): 0, deep: 0o500, filepath.Dir(deep): 0o500,
		filepath.Dir(lay.DB()): 0o500, lay.Data: 0o500, filepath.Join(place, "in"): 0o500, place: 0o500} {
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
	}
	purging.Allow(lay)
	if err := purging.Contents(lay); err != nil {
		t.Errorf("the contents: %v", err)
	}
	if err := purging.Rest(lay); err != nil {
		t.Errorf("the rest: %v", err)
	}
	if _, err := os.Lstat(lay.Data); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the data location is left: %v", err)
	}
	for _, dir := range []string{place, filepath.Join(place, "in")} {
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o500 {
			t.Errorf("%s: %v, %v", dir, fi, err)
		}
	}
	if _, err := os.Stat(filepath.Join(place, "in", "file")); err != nil {
		t.Error(err)
	}
}
