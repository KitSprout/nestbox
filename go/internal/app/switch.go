package app

import (
	"context"
	"database/sql"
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
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// switching is one run of the role "nestbox switch": a step of a switch of
// versions that needs this version's knowledge of the stored data. The one who
// drives the switch runs it, whatever its own version.
type switching struct {
	lay     layout.Layout
	clk     clock.Clock
	version string
	decls   []*decl.Decl
	errOut  io.Writer // the driver's log
	// driverGone says whether the driver's end of standard input is closed.
	driverGone func() bool
	// write writes one file; at, when set, is told each point of the work,
	// and its error ends it. Tests make them fail.
	write func(path string, data []byte, mode fs.FileMode) error
	at    func(point string) error
}

// extensionsLockTry is how long the lock of all extensions is waited for before
// the driver's log says so.
const extensionsLockTry = 2 * time.Second

const switchUsage = "nestbox runs 'nestbox switch' itself while a host goes from one version to another; " +
	"'nestbox update run' or 'nestbox install' begins that"

// Switch is the role "nestbox switch backup|convert --journal <path>": it saves
// the stored data, or converts it to this version's forms, for the switch that
// the journal at path records. Standard input is a pipe on which nothing comes:
// when its other end closes, the driver is gone and the command ends at once,
// wherever it is; the copy of the data is then put back by others. It returns 0
// when the step is done, 2 when it was called in another way and 1 otherwise,
// the reason on the last line of standard error.
func Switch(args []string, stdin *os.File, stderr io.Writer, e env) int {
	stage, path, ok := switchArgs(args)
	if !ok {
		fmt.Fprintln(stderr, switchUsage+".")
		return api.ExitUsage
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, switchlog.ErrorLine(err))
		return api.ExitError
	}
	lay, err := e.Layout()
	if err != nil {
		return fail(fmt.Errorf("the data location cannot be worked out: %w", err))
	}
	in, err := driverPipe(stdin)
	if err != nil {
		return fail(err)
	}
	go func() {
		_, _ = io.Copy(io.Discard, in)
		os.Exit(api.ExitError)
	}()
	s := &switching{lay: lay, clk: clock.Real(), version: version, decls: programDecls(), errOut: stderr,
		driverGone: func() bool { return pipeClosed(in) }, write: fsx.WriteFile, at: switchPoint}
	if s.at == nil {
		s.at = steeredPoints(os.Getenv, isTestBuild(), args[0])
	}
	if err := s.run(context.Background(), stage, path); err != nil {
		return fail(err)
	}
	return 0
}

// switchPoint is switching.at of the role; only tests set it.
var switchPoint func(point string) error

// switchArgs reads the role's arguments.
func switchArgs(args []string) (stage, path string, ok bool) {
	if len(args) == 2 {
		if p, has := strings.CutPrefix(args[1], "--journal="); has {
			args = []string{args[0], "--journal", p}
		}
	}
	if len(args) != 3 || args[1] != "--journal" || !filepath.IsAbs(args[2]) {
		return "", "", false
	}
	switch args[0] {
	case "backup":
		return switchlog.StageBackup, args[2], true
	case "convert":
		return switchlog.StageConvert, args[2], true
	}
	return "", "", false
}

// driverPipe is standard input as a pipe that can be looked at without
// waiting; anything else is no driver's.
func driverPipe(stdin *os.File) (*os.File, error) {
	fi, err := stdin.Stat()
	if err != nil || fi.Mode()&(fs.ModeNamedPipe|fs.ModeSocket) == 0 {
		return nil, errors.New(switchUsage)
	}
	syscall.ForkLock.RLock() // no program that is started meanwhile inherits it
	fd, err := syscall.Dup(int(stdin.Fd()))
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	if err := syscall.SetNonblock(fd, true); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "driver"), nil
}

// pipeClosed looks whether the other end of in is closed.
func pipeClosed(in *os.File) bool {
	c, err := in.SyscallConn()
	if err != nil {
		return true
	}
	closed := false
	err = c.Control(func(fd uintptr) {
		n, err := syscall.Read(int(fd), make([]byte, 1))
		closed = n == 0 && err == nil
	})
	return closed || err != nil
}

// run does one stage of the switch that the journal at path records. The lock
// comes before anything else, and stays until the process ends: whoever puts
// the data back waits for it.
func (s *switching) run(ctx context.Context, stage, path string) error {
	if !sameFile(path, s.lay.SwitchJournal()) {
		return fmt.Errorf("%s is not the journal of a switch in %s; %s", path, s.lay.Data, switchUsage)
	}
	release, err := switchlog.Lock(ctx, s.clk, s.lay)
	if err != nil {
		return err
	}
	defer release()
	if s.driverGone() {
		return errors.New("the process that drives the switch has ended")
	}
	j, err := switchlog.Read(path)
	if err != nil {
		return err
	}
	if j == nil || j.Result != nil || j.Kind != switchlog.KindConversion || j.Stage != stage || j.Set == "" {
		return fmt.Errorf("%s names no switch at the stage %s; %s", path, stage, switchUsage)
	}
	unlock, err := s.lockExtensions(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if stage == switchlog.StageBackup {
		return s.backup(ctx, j)
	}
	return s.convert(ctx, j)
}

func sameFile(a, b string) bool {
	same, err := fsx.SameFile(a, b)
	return err == nil && same
}

func (s *switching) point(name string) error {
	if s.at == nil {
		return nil
	}
	return s.at(name)
}

// lockExtensions keeps every other command out of the installed extensions: one
// typed in another terminal, of any version, may be writing there. It waits as
// long as the driver lets it, and says so first, since the last line it wrote
// is the reason when it is ended.
func (s *switching) lockExtensions(ctx context.Context) (release func(), err error) {
	held := map[string]func(){}
	release = func() {
		for _, r := range held {
			r()
		}
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	for {
		// Each extension's own lock first, as a command that prepares one
		// takes them, then the one of them all.
		names, err := s.extensions()
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			if held[n] == nil {
				if held[n], err = disk.LockExtension(ctx, s.lay, s.clk, n, func() {
					fmt.Fprintf(s.errOut, "another command holds the extension %s; waiting for it\n", n)
				}); err != nil {
					return nil, err
				}
			}
		}
		if _, err := os.Stat(s.lay.Extensions()); errors.Is(err, fs.ErrNotExist) {
			return release, nil
		}
		all, err := s.lockAllExtensions(ctx)
		if err != nil {
			return nil, err
		}
		if names, err = s.extensions(); err != nil {
			all()
			return nil, err
		}
		if !slices.ContainsFunc(names, func(n string) bool { return held[n] == nil }) {
			held[""] = all
			return release, nil
		}
		all() // one was added meanwhile
	}
}

func (s *switching) lockAllExtensions(ctx context.Context) (func(), error) {
	for said := false; ; said = true {
		release, err := fsx.LockWithin(ctx, s.clk, s.lay.ExtensionsLock(), extensionsLockTry)
		if !errors.Is(err, fsx.ErrLocked) {
			return release, err
		}
		if !said {
			fmt.Fprintln(s.errOut, "another command is changing the extensions; waiting for it")
		}
	}
}

// extensions are the names of the extensions' folders.
func (s *switching) extensions() ([]string, error) {
	entries, err := os.ReadDir(s.lay.Extensions())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && manifest.CheckName(e.Name()) == nil {
			out = append(out, e.Name())
		}
	}
	return out, err
}

// convert brings the data to this program's forms, one format after the
// other, by the converters its modules declare. The copy of the data must be
// complete: whatever goes wrong here is undone from it.
func (s *switching) convert(ctx context.Context, j *switchlog.Journal) error {
	list, err := switchlog.ReadList(s.lay.BackupSet(j.Set))
	if err != nil {
		return err
	}
	if list == nil {
		return fmt.Errorf("the copy of the data %s is not complete; nothing is converted", j.Set)
	}
	c := &conversion{s: s, set: j.Set, saved: map[string]bool{}}
	for _, f := range list.Files {
		c.saved[f.Path] = true
	}
	for _, p := range list.Absent {
		c.saved[p] = true
	}
	if err := c.loadLines(); err != nil {
		return err
	}
	if err := s.takeCopy(ctx, c, j.From); err != nil {
		return err
	}
	forms := formsIn(s.lay, s.decls)
	if err := s.canConvert(forms); err != nil {
		return err
	}
	// The database comes last: the settings take in what it holds in the earlier form.
	slices.SortStableFunc(forms, func(a, b decl.HostForm) int {
		last := func(f decl.HostForm) int { return map[bool]int{true: 1}[f.Name == store.FormatName] }
		return last(a) - last(b)
	})
	database := false
	for _, f := range forms {
		if !f.NeedsConversion() {
			continue
		}
		if err := s.point("converting " + f.Name); err != nil {
			return err
		}
		if f.Name == store.FormatName {
			database, err = true, s.convertDatabase(ctx, c)
		} else {
			err = s.convertFiles(ctx, c, f)
		}
		if err != nil {
			return fmt.Errorf("converting %s: %w", f.Label, err)
		}
	}
	if err := s.dropFiles(ctx, c); err != nil {
		return err
	}
	if database {
		// A copy of the new form exists from now on: the earlier ones are of
		// no use to this version.
		if err := s.point("copying the database"); err != nil {
			return err
		}
		if _, err := store.CopyNow(s.lay.DB(), s.lay.DBBackups(), s.clk, store.Form); err != nil {
			return fmt.Errorf("copying the converted database: %w", err)
		}
	}
	if err := s.point("recording"); err != nil {
		return err
	}
	recorded, err := switchlog.ReadRecord(s.lay, j.ID)
	if err == nil && len(recorded) == 0 { // else it was cut off after this
		err = switchlog.WriteRecord(s.lay, s.clk, j.ID, s.version, c.lines)
	}
	if err != nil {
		return fmt.Errorf("recording what was converted: %w", err)
	}
	return nil
}

// dropFiles deletes the files whose content is in the database now; also those that a
// conversion left which was cut off before it came to it.
func (s *switching) dropFiles(ctx context.Context, c *conversion) error {
	forms := formsIn(s.lay, s.decls)
	if f := forms[slices.IndexFunc(forms, hostFormNamed(store.FormatName))]; !f.Present || f.Form != store.Form {
		return nil // nothing was carried into it
	}
	var drops [][]string
	db, err := store.OpenReadOnly(s.lay.DB(), store.Form)
	if err != nil {
		return err
	}
	err = db.Tx(ctx, func(tx *store.Tx) error {
		c.tx = tx.Tx
		defer func() { c.tx = nil }()
		for _, d := range s.decls {
			for _, v := range d.Converters() {
				if v.Drops == nil {
					continue
				}
				files, err := v.Drops(c)
				if err != nil {
					return err
				}
				drops = append(drops, files)
			}
		}
		return nil
	})
	if err := errors.Join(err, db.Close()); err != nil {
		return err
	}
	for _, f := range slices.Concat(drops...) {
		if err := s.point("dropping files"); err != nil {
			return err
		}
		if err := c.Remove(f); err != nil {
			return err
		}
	}
	return nil
}

// takeCopy puts the newest whole copy in place of a database that is missing or
// damaged; what lay there is in the set. A copy of a later form than the settings
// files is what a switch that went back left, and is passed over. Without a copy a
// start does what it does for such a database; but where other files hold what is to
// be a part of it, an empty one takes its place first, as the version from would have
// made it.
func (s *switching) takeCopy(ctx context.Context, c *conversion, from string) error {
	if err := c.mayChange(databasePath); err != nil {
		return err
	}
	form, forms := store.Form, formsIn(s.lay, s.decls)
	if f := forms[slices.IndexFunc(forms, hostFormNamed(settings.FormatName))]; f.NeedsConversion() {
		form = f.Form
	}
	t, err := store.TakeNewestCopy(s.lay, form)
	if err != nil || t.Name == "" && !t.Lost {
		return err
	}
	how := "missing"
	if t.Damaged {
		how = "damaged"
	}
	if !t.Lost {
		c.Changed(databasePath, "", fmt.Sprintf("The database was %s. Its newest whole copy, %s of %s UTC, took its place; what was recorded "+
			"after that is not in it.", how, t.Name, t.At.UTC().Format("2006-01-02 15:04")), true)
		return s.point("the copy in place")
	}
	if there, err := s.carriesFiles(); err != nil || !there || form == store.Form {
		return err
	}
	if err := store.MakeEmpty(ctx, s.lay, form, from, t.Damaged, s.modules()); err != nil {
		return fmt.Errorf("making an empty database: %w", err)
	}
	c.Changed(databasePath, "", fmt.Sprintf("The database was %s and has no copy, so an empty one took its place. The settings, the folders and the "+
		"installed extensions are kept; what was recorded beside them is gone.", how), true)
	return s.point("the empty database in place")
}

// carriesFiles says whether there are files that a converter carries into the
// database.
func (s *switching) carriesFiles() (bool, error) {
	for _, d := range s.decls {
		for _, v := range d.Converters() {
			for _, p := range v.Converts {
				if v.Format != store.FormatName || !isPath(p) {
					continue
				}
				if at, err := s.matching(p); err != nil || len(at) > 0 {
					return len(at) > 0, err
				}
			}
		}
	}
	return false, nil
}

// canConvert refuses forms this program cannot bring to its own.
func (s *switching) canConvert(forms decl.HostForms) error {
	for _, f := range forms {
		if f.Problem != "" && slices.ContainsFunc(programFormats(s.decls), func(d decl.Format) bool { return d.Name == f.Name && d.Copied }) {
			return fmt.Errorf("the form of %s cannot be read: %s", f.Label, f.Problem)
		}
	}
	if newer := forms.TooNew(); len(newer) > 0 {
		f := newer[0]
		return fmt.Errorf("nestbox %s reads %s up to form %d, and form %d is on this host", s.version, f.Label, f.Reads, f.Form)
	}
	if older := forms.TooOld(); len(older) > 0 {
		f := older[0]
		if f.NeverConverted() {
			return &store.OlderError{WrittenBy: f.WrittenBy, Form: f.Form, Reader: store.Form, Data: s.lay.Data}
		}
		return fmt.Errorf("nestbox %s converts %s from form %d on, and form %d is on this host", s.version, f.Label, f.ConvertsFrom, f.Form)
	}
	return nil
}

// modules are the modules with tables, in their order.
func (s *switching) modules() []store.Module {
	var mods []store.Module
	for _, d := range s.decls {
		if d.Module() != "store" && len(d.Migrations()) > 0 {
			mods = append(mods, store.Module{Name: d.Module(), Migrations: d.Migrations()})
		}
	}
	return mods
}

func (s *switching) convertDatabase(ctx context.Context, c *conversion) error {
	_, err := store.Convert(ctx, s.lay.DB(), store.Conversion{Reader: store.Form, Version: s.version, Modules: s.modules(),
		Step: func(tx *sql.Tx, from int) error {
			c.tx = tx
			defer func() { c.tx = nil }()
			if err := s.runConverters(c, store.FormatName, from); err != nil {
				return err
			}
			if err := c.keepLines(); err != nil {
				return err
			}
			return s.point("in the database")
		}})
	return err
}

// convertFiles converts a format of files, beside the database as it is.
func (s *switching) convertFiles(ctx context.Context, c *conversion, f decl.HostForm) error {
	opened := false
	err := store.Read(ctx, s.lay.DB(), func(tx *sql.Tx) error {
		opened = true
		c.tx = tx
		defer func() { c.tx = nil }()
		return s.convertFilesTo(c, f)
	})
	if !opened && (errors.Is(err, store.ErrMissing) || store.Damaged(err)) { // it has no copy, and the start tells of it
		return s.convertFilesTo(c, f)
	}
	return err
}

func (s *switching) convertFilesTo(c *conversion, f decl.HostForm) error {
	for from := f.Form; from < f.Writes; from++ {
		if err := s.runConverters(c, f.Name, from); err != nil {
			return err
		}
	}
	return nil
}

// runConverters runs the converters of one step in the order of the modules.
// The tables they name are counted first, as they were.
func (s *switching) runConverters(c *conversion, format string, from int) error {
	counted := map[string]bool{}
	for _, d := range s.decls {
		for _, v := range d.Converters() {
			if v.Format != format || v.From != from {
				continue
			}
			for _, name := range v.Converts {
				table, _, _ := strings.Cut(name, ".")
				if c.tx == nil || isPath(name) || counted[table] {
					continue
				}
				counted[table] = true
				if err := c.countTable(table); err != nil {
					return err
				}
			}
			if err := v.Run(c); err != nil {
				return err
			}
		}
	}
	return nil
}

// isPath tells a file that a converter names from a table or a column.
func isPath(name string) bool { return strings.Contains(name, "/") }

// conversion is what the converters work with (decl.Conversion).
type conversion struct {
	s     *switching
	set   string
	saved map[string]bool // the paths the copy of the data holds or names as absent
	tx    *sql.Tx
	lines []switchlog.Line
	// kept is how many of the lines are in the file beside the copy of the data, and
	// earlier how many of them a conversion that was cut off left there.
	kept, earlier int
}

func (c *conversion) linesFile() string {
	return filepath.Join(c.s.lay.BackupSet(c.set), "converted.json")
}

// loadLines takes up what a conversion that was cut off had found: what it converted
// says nothing of that any more.
func (c *conversion) loadLines() error {
	b, there, err := fsx.ReadIfExists(c.linesFile())
	if err != nil || !there {
		return err
	}
	if err := json.Unmarshal(b, &c.lines); err != nil {
		return fmt.Errorf("%s: %w", c.linesFile(), err)
	}
	c.kept, c.earlier = len(c.lines), len(c.lines)
	return nil
}

// keepLines writes down what was found, before anything is changed by it.
func (c *conversion) keepLines() error {
	if c.kept == len(c.lines) {
		return nil
	}
	b, err := json.Marshal(c.lines)
	if err == nil {
		err = fsx.WriteFile(c.linesFile(), b, layout.FileMode)
	}
	if err != nil {
		return fmt.Errorf("what was converted: %w", err)
	}
	c.kept = len(c.lines)
	return nil
}

// add notes a line, unless a conversion that was cut off did.
func (c *conversion) add(l switchlog.Line) {
	if !slices.ContainsFunc(c.lines[:c.earlier], func(was switchlog.Line) bool {
		return was.What == l.What && was.Entry == l.Entry && was.Text == l.Text
	}) {
		c.lines = append(c.lines, l)
	}
}

func (c *conversion) Set() string    { return c.set }
func (c *conversion) Now() time.Time { return c.s.clk.Now() }
func (c *conversion) Tx() *sql.Tx    { return c.tx }

func (c *conversion) place(path string) string {
	return filepath.Join(c.s.lay.Data, filepath.FromSlash(path))
}

func (c *conversion) Place(path string) string { return c.place(path) }

func (c *conversion) Files(pattern string) ([]string, error) { return c.s.matching(pattern) }

func (c *conversion) Read(path string) ([]byte, bool, error) { return fsx.ReadIfExists(c.place(path)) }

func (c *conversion) mayChange(path string) error {
	if !c.saved[path] {
		return fmt.Errorf("%s is not in the copy of the data, so it is not changed", path)
	}
	return nil
}

// Write keeps the mode of a file that is there.
func (c *conversion) Write(path string, data []byte) error {
	if err := errors.Join(c.mayChange(path), c.keepLines()); err != nil {
		return err
	}
	to, mode := c.place(path), fs.FileMode(layout.FileMode)
	if fi, err := os.Stat(to); err == nil {
		mode = fi.Mode().Perm()
	} else if err := os.MkdirAll(filepath.Dir(to), layout.DirMode); err != nil {
		return err
	}
	if err := c.s.write(to, data, mode); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func (c *conversion) Remove(path string) error {
	if err := errors.Join(c.mayChange(path), c.keepLines()); err != nil {
		return err
	}
	if err := os.Remove(c.place(path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (c *conversion) Count(what string, entries int) {
	c.add(switchlog.Line{What: what, Entries: entries})
}

func (c *conversion) Changed(what, entry, text string, tell bool) {
	c.add(switchlog.Line{What: what, Entry: entry, Text: text, Tell: tell})
}

// countTable records how many rows a table has; one that is not there has no
// line.
func (c *conversion) countTable(table string) error {
	var n int
	if err := c.tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil || n == 0 {
		return err
	}
	if err := c.tx.QueryRow(`SELECT count(*) FROM "` + strings.ReplaceAll(table, `"`, `""`) + `"`).Scan(&n); err != nil {
		return err
	}
	c.Count(table, n)
	return nil
}

var _ decl.Conversion = (*conversion)(nil)
