package decl

import (
	"database/sql"
	"fmt"
	"slices"
	"time"
)

// SettingsForm is the form of nestbox's settings files that this program reads
// and writes. It stands here since the database's package asks for it too and
// cannot import the settings'.
const SettingsForm = 2

// Format is one long-kept format: a form of stored data that a later or an
// earlier version of nestbox finds. Its number starts at 1 and rises when what
// was there changes its meaning or goes; what is only added leaves it.
type Format struct {
	Name  string
	Label string // what a person calls it: "the settings files"
	Where string // where it lies, in words
	// Writes is the form this program writes, Reads its reader number: the
	// highest form it reads. It reads a lower one only by converting it.
	Writes, Reads int
	// Steps are the earlier forms this program converts, the oldest first,
	// each to the next form, up to the one it writes.
	Steps []Step
	// Copied: the copy made before a conversion holds it.
	Copied bool
	// Look finds the form on this host, in the data location data; nil for a
	// format that lies elsewhere.
	Look func(data string) (Found, error)
}

// Step is one earlier form that is still converted, to the form after it.
// Version is the oldest nestbox whose data in that form is taken.
type Step struct {
	From    int
	Version string
}

// Found is what Look found of a format.
type Found struct {
	Present bool
	// Form is the form's number; 0 for data from before the first one.
	Form int
	// WrittenBy is the version that wrote it, where the data says so.
	WrittenBy string
}

// Converter carries data of one form of a format to the next. The formats'
// steps say which forms are converted; each module adds the converters of
// what it owns.
type Converter struct {
	Format string
	From   int
	// Converts names what it takes: a table ("holds"), a column
	// ("changes.content"), or a file by its path in the data location, where
	// "*" stands for one name ("extensions/*/record.json"). The copy made
	// before a conversion holds these files.
	Converts []string
	// Makes gives the files it may create, for the name of that copy: those
	// that are not there when the copy is made go when it is put back.
	Makes func(set string) []string
	Run   func(Conversion) error
	// Drops gives, of the files that a converter carried into the database, those that
	// go once that is written for good: whoever begins the conversion again after it was
	// cut off still finds them. Tx is then for reading what was written. nil: none.
	Drops func(Conversion) ([]string, error)
}

// Conversion is what a converter works with. It has no network, no warden and
// no Claude Code, and a conversion that fails is undone as a whole.
type Conversion interface {
	// Set is the name of the copy made before the conversion.
	Set() string
	// Now is the time of the conversion.
	Now() time.Time
	// Tx is the one transaction the database is converted in. For another format,
	// which is converted before the database, it only reads, and is nil where there
	// is no database.
	Tx() *sql.Tx
	// Place is the full path of a file in the data location, to name it.
	Place(path string) string
	// Files are the paths that match a pattern as Converts takes it, in order.
	Files(pattern string) ([]string, error)
	// Read, Write and Remove work on files by their paths in the data
	// location. A file that the copy neither holds nor names as absent is
	// not written or removed, and that is an error.
	Read(path string) (data []byte, ok bool, err error)
	Write(path string, data []byte) error
	Remove(path string) error
	// Count records how many entries what (a table or a file) had.
	Count(what string, entries int)
	// Changed records an entry of what that could not be kept as it was, and
	// what became of it, as a sentence. tell marks a line the user is to know.
	Changed(what, entry, text string, tell bool)
}

// HostForm is one long-kept format on this host, beside what this program
// does with it.
type HostForm struct {
	Name  string
	Label string
	Found
	Reads        int    // the highest form this program reads
	Writes       int    // the form it writes
	ConvertsFrom int    // the lowest form it converts, or Writes
	Problem      string // why the form could not be read, "" when it was
}

// NeedsConversion: the form is an earlier one that this program converts.
func (f HostForm) NeedsConversion() bool {
	return f.Present && f.Form < f.Writes && f.Form >= f.ConvertsFrom
}

// TooNew: the form is above this program's reader number.
func (f HostForm) TooNew() bool { return f.Present && f.Form > f.Reads }

// TooOld: the form is older than those this program converts.
func (f HostForm) TooOld() bool { return f.Present && f.Form < f.ConvertsFrom }

// NeverConverted: the data is from before the first form, which no release
// converts; there is no version to go to first.
func (f HostForm) NeverConverted() bool { return f.Present && f.Form < 1 }

// HostForms are the long-kept formats on this host.
type HostForms []HostForm

// NeedConversion says whether this program must convert the data before it
// can work with it, and can.
func (h HostForms) NeedConversion() bool {
	return slices.ContainsFunc(h, HostForm.NeedsConversion) && len(h.TooNew())+len(h.TooOld()) == 0
}

// TooNew are the formats this program cannot read, TooOld those it does not
// convert any more.
func (h HostForms) TooNew() HostForms { return h.those(HostForm.TooNew) }
func (h HostForms) TooOld() HostForms { return h.those(HostForm.TooOld) }

func (h HostForms) those(is func(HostForm) bool) HostForms {
	var out HostForms
	for _, f := range h {
		if is(f) {
			out = append(out, f)
		}
	}
	return out
}

// checkFormats finds every format without a number, whose steps do not lead
// one by one to the form it writes, and every converter without its step.
func checkFormats(decls []*Decl, bad func(string, ...any)) {
	steps := map[string]bool{}
	key := func(format string, from int) string { return fmt.Sprintf("%s %d", format, from) }
	for _, d := range decls {
		for _, f := range d.formats {
			if !wordName.form.MatchString(f.Name) || f.Label == "" || f.Where == "" {
				bad("format %q: needs a lowercase name, what a person calls it and where it lies", f.Name)
			}
			if f.Writes < 1 || f.Reads < f.Writes {
				bad("format %q: it writes form %d and reads up to %d", f.Name, f.Writes, f.Reads)
			}
			for i, s := range f.Steps {
				if s.From != f.Writes-len(f.Steps)+i || s.From < 1 || s.Version == "" {
					bad("format %q: its steps must lead one by one to form %d, each with the oldest version", f.Name, f.Writes)
					break
				}
				steps[key(f.Name, s.From)] = true
			}
		}
	}
	for _, d := range decls {
		for _, c := range d.converters {
			if !steps[key(c.Format, c.From)] {
				bad("%s: a converter of %q from form %d, which no format declares as a step", d.module, c.Format, c.From)
			}
			if len(c.Converts) == 0 || c.Run == nil {
				bad("%s: a converter of %q names nothing it converts", d.module, c.Format)
			}
		}
	}
}
