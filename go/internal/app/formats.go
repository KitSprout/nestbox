package app

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// switchDecl declares what the role "nestbox switch" owns: the long-kept
// formats that belong to no module, and the converter of the settings files,
// which needs every module's keys. The modules declare the others beside their
// tables.
func switchDecl() *decl.Decl {
	d := decl.New("switch")
	d.Format(settings.Format(lookSettings))
	d.Format(switchlog.Formats()...)
	d.Format(decl.Format{Name: "spool", Where: "run/spool/", Writes: 1, Reads: 1, Look: lookSpool})
	d.Converter(convertSettings())
	return d
}

// programFormats are the long-kept formats of the program.
func programFormats(decls []*decl.Decl) []decl.Format {
	var out []decl.Format
	for _, d := range decls {
		out = append(out, d.Formats()...)
	}
	return out
}

// Reads is the reader number of each long-kept format, by its name: the
// highest form this program reads.
func Reads() map[string]int {
	out := map[string]int{}
	for _, f := range programFormats(programDecls()) {
		out[f.Name] = f.Reads
	}
	return out
}

// ConvertsFrom is the oldest version of nestbox whose data this program
// converts; "" when it converts none.
func ConvertsFrom() string {
	from := ""
	for _, f := range programFormats(programDecls()) {
		if len(f.Steps) > 0 && (from == "" || releases.Compare(f.Steps[0].Version, from) > 0) {
			from = f.Steps[0].Version
		}
	}
	return from
}

// hostForms finds the form of each long-kept format in the data location,
// beside what this program does with it. It changes nothing.
func hostForms(lay layout.Layout) decl.HostForms { return formsIn(lay, programDecls()) }

func formsIn(lay layout.Layout, decls []*decl.Decl) decl.HostForms {
	var out decl.HostForms
	for _, f := range programFormats(decls) {
		h := decl.HostForm{Name: f.Name, Reads: f.Reads, Writes: f.Writes, ConvertsFrom: f.Writes - len(f.Steps)}
		if f.Look != nil {
			found, err := f.Look(lay.Data)
			if h.Found = found; err != nil {
				h.Problem = err.Error()
			}
		}
		out = append(out, h)
	}
	return out
}

// lookSettings finds the form of nestbox's settings files. The confirmed
// copies, which nestbox writes, go before the files, which anybody edits: an
// old first line in an edit does not make the whole host's data old. Where
// nothing states a form, it is that of the database they were kept beside.
func lookSettings(data string) (decl.Found, error) {
	lay := layout.Layout{Data: data}
	var out decl.Found
	for _, dir := range []string{lay.Confirmed(), filepath.Dir(lay.HostSettings())} {
		for _, f := range settings.AllFiles {
			b, err := os.ReadFile(filepath.Join(dir, f.Name()))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return out, err
			}
			out.Present = true
			if form, err := settings.FormatOf(b); err == nil { // one that does not read says nothing
				out.Form = max(out.Form, form)
			}
		}
		if out.Form > 0 {
			return out, nil
		}
	}
	if !out.Present {
		return out, nil
	}
	db, err := databaseLook(data)
	if out.Form = settings.FormatVersion; err == nil && db.Present {
		out.Form = max(1, db.Form)
	}
	return out, nil
}

// databaseLook is the look of the database's format, as the store declares it.
func databaseLook(data string) (decl.Found, error) {
	d := decl.New("store")
	store.Declare(d)
	return d.Formats()[0].Look(data)
}

// lookSpool finds the highest form among the signals left in the spool.
func lookSpool(data string) (decl.Found, error) {
	dir := layout.Layout{Data: data}.Spool()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return decl.Found{}, nil
	}
	var out decl.Found
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue // being written
		}
		var v struct {
			V int `json:"v"`
		}
		if b, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil && json.Unmarshal(b, &v) == nil && v.V > 0 {
			out = decl.Found{Present: true, Form: max(out.Form, v.V)}
		}
	}
	return out, err
}

// hostFormNamed finds a format's form among those of a host.
func hostFormNamed(name string) func(decl.HostForm) bool {
	return func(f decl.HostForm) bool { return f.Name == name }
}
