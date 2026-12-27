package integration

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/switching"
)

// The newer version of the switch scenarios is this test binary, published and
// placed as the executable of newVersion. It is what a later version is to the
// one before: it judges extensions, copies and converts the data on that
// version's behalf, and its keeper takes the process over. What is not of the
// switch (its warden, its hooks and tools, its commands) it leaves to this
// source's program built as newVersion, which also ends the switch.
//
// The folder target in the host's home, beside the data location, steers it
// and holds what it notes:
//
//	nestbox          the program built as newVersion
//	backup.do, convert.do, keeper.do
//	                 what the part does once its work is done: "fail <line>"
//	                 writes the line to its error output and fails (the keeper
//	                 hands the process back); "hold", of the two commands, notes
//	                 <part>.held, waits for the file <part>.go and does what that
//	                 says, or ends when its standard input closes
//	before           the data as the copy found it (dataSums)
//	switch.json, keeper-state.json, keeper.json
//	                 what the keeper found when it took over

// targetDir is the folder target of a data location.
func targetDir(data string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(data)), "target")
}

// runsAsTarget says whether this process was started as the newer version.
func runsAsTarget() bool { return filepath.Base(os.Args[0]) == "nestbox" }

// target runs this test binary as the newer version and returns its exit code.
func target() int {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe) // it may be started through bin/nestbox
	}
	if err != nil {
		return targetFailed(err)
	}
	r := targetRun{lay: layout.Layout{Data: filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(exe))))}}
	r.dir = targetDir(r.lay.Data)
	args := os.Args[1:]
	switch {
	case len(args) == 4 && args[0] == "extensions" && args[1] == "check":
		fmt.Println(`{"ok":false,"problems":["interface 1 is not served by this version"]}`)
		return 1
	case len(args) == 4 && args[0] == "switch" && args[2] == "--journal":
		err = r.command(args[1], args[3])
	case len(args) == 1 && args[0] == "keeper":
		err = r.keeper()
	default:
		err = r.program(args)
	}
	if err != nil {
		return targetFailed(err)
	}
	return 0
}

func targetFailed(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 1
}

type targetRun struct {
	lay layout.Layout
	dir string
}

// program puts the program built as newVersion in this process's place.
func (r targetRun) program(args []string) error {
	exe := filepath.Join(r.dir, "nestbox")
	return fmt.Errorf("%s: %w", exe, syscall.Exec(exe, append([]string{exe}, args...), os.Environ()))
}

// told does what the part's file says.
func (r targetRun) told(part string) error {
	do, _ := os.ReadFile(filepath.Join(r.dir, part+".do"))
	if string(do) == "hold" {
		closed := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(closed) }()
		if err := os.WriteFile(filepath.Join(r.dir, part+".held"), nil, 0o600); err != nil {
			return err
		}
		for err := error(fs.ErrNotExist); err != nil; {
			select {
			case <-closed:
				return errors.New("the keeper is gone")
			case <-realClock.NewTimer(poll).C():
				do, err = os.ReadFile(filepath.Join(r.dir, part+".go"))
			}
		}
	}
	if line, ok := strings.CutPrefix(string(do), "fail "); ok {
		return errors.New(line)
	}
	return nil
}

// command is `switch backup` or `switch convert`.
func (r targetRun) command(what, journal string) error {
	release, err := switching.Lock(context.Background(), realClock, r.lay)
	if err != nil {
		return err
	}
	defer release()
	j, err := switching.Read(journal)
	if err != nil || j == nil || j.Stage != what || j.Driver == nil || j.Driver.PID != os.Getppid() {
		return fmt.Errorf("the journal %+v is not at %s with the keeper %d as its driver (%v)", j, what, os.Getppid(), err)
	}
	switch what {
	case "backup":
		err = r.backup(j)
	case "convert":
		err = r.convert()
	}
	if err != nil {
		return err
	}
	return r.told(what)
}

// inSet says whether the file at the relative path rel belongs into a set.
func inSet(rel string) bool {
	for _, pattern := range []string{"state/nestbox.db*", "config/*.toml", "extensions/*/record.json"} {
		if ok, _ := filepath.Match(pattern, rel); ok {
			return true
		}
	}
	return false
}

func (r targetRun) backup(j *switching.Journal) error {
	sums, err := dataSums(r.lay.Data)
	if err != nil {
		return err
	}
	if err := writeSums(filepath.Join(r.dir, "before"), sums); err != nil {
		return err
	}
	l := switching.SetList{Schema: switching.Schema, ID: j.Set, WrittenBy: newVersion, At: switching.At(realClock.Now()),
		Versions: switching.SetVersions{Nestbox: j.From}, Formats: map[string]int{"database": 1, "settings": 1},
		Files: []switching.SetFile{}, Absent: []string{}}
	for rel := range sums {
		if !inSet(rel) {
			continue
		}
		from, stored := filepath.Join(r.lay.Data, rel), "files/"+rel
		fi, err := os.Stat(from)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		if err := putFile(filepath.Join(r.lay.BackupSet(j.Set), stored), b); err != nil {
			return err
		}
		l.Files = append(l.Files, switching.SetFile{Path: rel, Stored: stored, SHA256: fmt.Sprintf("%x", sha256.Sum256(b)),
			Size: fi.Size(), Mode: fmt.Sprintf("%04o", fi.Mode().Perm())})
	}
	for _, rel := range []string{"config/host.toml", "config/rules.toml"} {
		if sums[rel] == "" {
			l.Absent = append(l.Absent, rel)
		}
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return putFile(filepath.Join(r.lay.BackupSet(j.Set), switching.ListName), b)
}

// convertedMark is the comment that the conversion adds to host.toml.
const convertedMark = "# converted by " + newVersion + "\n"

// convert changes the database, a settings file and an extension's record, and
// adds a file, all in ways that this source's program reads.
func (r targetRun) convert() error {
	db, err := store.Open(r.lay, store.Options{Reader: 1, Version: newVersion})
	if err != nil {
		return err
	}
	err = db.Migrate(store.Module{Name: "later", Migrations: []decl.Migration{
		{Version: 1, SQL: "CREATE TABLE later_things (x INTEGER)", MinReader: 1}}})
	if err := errors.Join(err, db.Close()); err != nil {
		return err
	}
	files := map[string]string{r.lay.HostSettings(): convertedMark, r.lay.RulesSettings(): convertedMark}
	records, _ := filepath.Glob(r.lay.ExtensionRecord("*"))
	for _, p := range records {
		files[p] = "\n"
	}
	for p, more := range files {
		b, err := os.ReadFile(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := putFile(p, append(b, more...)); err != nil {
			return err
		}
	}
	return nil
}

// tookOver is what the newer version's keeper notes of itself.
type tookOver struct {
	PID int
	// Converted: the data it finds is what the conversion left.
	Converted bool
}

// keeper is the newer version's keeper right after the exec. One whose start
// is to fail puts the data back, writes the result and hands the process back,
// as any version does by the set's list; else the program goes on in its place.
func (r targetRun) keeper() error {
	for name, from := range map[string]string{"switch.json": r.lay.SwitchJournal(), "keeper-state.json": r.lay.KeeperState()} {
		b, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		if err := putFile(filepath.Join(r.dir, name), b); err != nil {
			return err
		}
	}
	note := tookOver{PID: os.Getpid(), Converted: r.converted()}
	b, _ := json.Marshal(note)
	if err := putFile(filepath.Join(r.dir, "keeper.json"), b); err != nil {
		return err
	}
	why := r.told("keeper")
	if why == nil {
		return r.program([]string{"keeper"})
	}
	j, err := switching.Read(r.lay.SwitchJournal())
	if err != nil {
		return err
	}
	j.Begin(switching.StageStart, realClock.Now())
	if err := switching.Write(r.lay.SwitchJournal(), j); err != nil {
		return err
	}
	release, err := switching.Lock(context.Background(), realClock, r.lay)
	if err != nil {
		return err
	}
	if err := switching.PutBack(r.lay, j.Set); err != nil {
		return err
	}
	j.End(switching.OutcomeReturned, switching.CodeStartFailed, why.Error(), realClock.Now())
	if err := switching.Write(r.lay.SwitchJournal(), j); err != nil {
		return err
	}
	release()
	before, err := os.Readlink(r.lay.Bin())
	if err != nil {
		return err
	}
	return syscall.Exec(before, []string{before, "keeper"}, os.Environ())
}

func (r targetRun) converted() bool {
	db, err := store.OpenReadOnly(r.lay.DB(), 1)
	if err != nil {
		return false
	}
	defer db.Close()
	n := 0
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM later_things`).Scan(&n)
	})
	b, _ := os.ReadFile(r.lay.HostSettings())
	_, missing := os.Stat(r.lay.RulesSettings())
	return err == nil && strings.HasSuffix(string(b), convertedMark) && missing == nil
}

func putFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// dataSums gives the mode and the hash of every file of the data that a
// conversion may touch, by its path in the data location data; the journal, the
// lock files and the copies are none.
func dataSums(data string) (map[string]string, error) {
	lay, out := layout.Layout{Data: data}, map[string]string{}
	for _, dir := range []string{"state", "config", "extensions"} {
		err := filepath.WalkDir(filepath.Join(data, dir), func(p string, d fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return nil
			case err != nil:
				return err
			case p == lay.DBBackups():
				return filepath.SkipDir
			case !d.Type().IsRegular() || p == lay.SwitchJournal() || strings.HasSuffix(p, "lock"):
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			b, err := os.ReadFile(p)
			rel, _ := filepath.Rel(data, p)
			out[filepath.ToSlash(rel)] = fmt.Sprintf("%v %x", fi.Mode(), sha256.Sum256(b))
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// writeSums writes sums, one file in a line.
func writeSums(path string, sums map[string]string) error {
	return putFile(path, []byte(sumLines(sums)))
}

func sumLines(sums map[string]string) string {
	var lines []string
	for p, s := range sums {
		lines = append(lines, p+" "+s+"\n")
	}
	slices.Sort(lines)
	return strings.Join(lines, "")
}
