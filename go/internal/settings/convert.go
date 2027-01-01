package settings

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// FormatName is the name of the settings files among the long-kept formats.
const FormatName = "settings"

// Format declares the settings files and their confirmed copies as a
// long-kept format. look finds their form, which takes more than the files
// where none of them states it.
func Format(look func(data string) (decl.Found, error)) decl.Format {
	return decl.Format{Name: FormatName, Label: "the settings files", Where: "config/ and state/confirmed/", Writes: FormatVersion, Reads: FormatVersion,
		Copied: true, Steps: []decl.Step{{From: 1, Version: "0.4.1"}}, Look: look}
}

// AllFiles are nestbox's settings files.
var AllFiles = allFiles

// FormatOf is the format version a file's content states; 0 when it states
// none, and an error when the content is no TOML.
func FormatOf(content []byte) (int, error) {
	var doc struct {
		Schema any `toml:"schema"`
	}
	if _, err := toml.Decode(string(content), &doc); err != nil {
		return 0, err
	}
	if doc.Schema == nil {
		return 0, nil
	}
	return schemaKey.decode(doc.Schema)
}

// Convert is Former.Convert for a file that stands alone, where nothing else of the
// host is known: only the host's own file says whether the user was asked.
func Convert(f File, content []byte, from int) ([]byte, []Note, error) {
	w := Former{Form: from}
	if doc, err := decodeDoc(strings.TrimPrefix(string(content), byteOrderMark)); err == nil && f == HostFile {
		w.Asks = asksIn(doc)
	}
	return w.Convert(f, content)
}

// Convert is content, the settings file f in w's form or stating no form,
// in the next form, and what of it could not be kept as it was. The keys that the
// next form writes in another way are changed; comments and all else stay byte
// for byte. Content that is no TOML is an error.
func (w Former) Convert(f File, content []byte) ([]byte, []Note, error) {
	from := w.Form
	form, err := FormatOf(content)
	if err != nil {
		return nil, nil, fmt.Errorf("not valid TOML: %w", err)
	}
	if form != 0 && form != from {
		return nil, nil, fmt.Errorf("format version %d, where %d was expected", form, from)
	}
	out, err := withFormat(content, from+1)
	if err != nil {
		return nil, nil, err
	}
	if form, err := FormatOf(out); err != nil || form != from+1 {
		return nil, nil, fmt.Errorf("the format version cannot be changed in it (form %d: %v)", form, err)
	}
	src, marked := strings.CutPrefix(string(out), byteOrderMark)
	src, notes := w.convertKeys(src, f, formerKeys[from])
	src, more := w.withLists(src, f)
	notes = append(notes, more...)
	if marked {
		src = byteOrderMark + src
	}
	return []byte(src), notes, nil
}

// byteOrderMark stands at the start of a file that some editors write.
const byteOrderMark = "\xef\xbb\xbf"

// ByHand is content, the settings file f that no nestbox has taken up yet, in the
// form this version reads: somebody may have written it for the version of before.
// What cannot be converted stays as it is and is told as any file that does not
// read. The notes are what of it could not be kept as it was.
func ByHand(f File, content []byte) ([]byte, []Note) {
	form, err := FormatOf(content)
	if err != nil || form == 0 {
		return content, nil
	}
	out := content
	var notes []Note
	for ; form < FormatVersion; form++ {
		next, more, err := Convert(f, out, form)
		if err != nil {
			return content, nil
		}
		out, notes = next, append(notes, more...)
	}
	return out, notes
}

// withFormat is content that states the format version form, on the first line
// where it stated none.
func withFormat(content []byte, form int) ([]byte, error) {
	src, marked := strings.CutPrefix(string(content), byteOrderMark)
	mark := ""
	if marked {
		mark = byteOrderMark
	}
	items, err := scan(src)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if it.kind == itemTable || it.kind == itemArrayTable {
			break
		}
		if it.kind == itemKeyVal && it.key == "schema" {
			return []byte(mark + src[:it.valStart] + strconv.Itoa(form) + src[it.valEnd:]), nil
		}
	}
	end := "\n"
	if i := strings.IndexByte(src, '\n'); i > 0 && src[i-1] == '\r' {
		end = "\r\n"
	}
	return []byte(mark + "schema = " + strconv.Itoa(form) + end + src), nil
}

// FormerCopy is the name, in the folder of the confirmed copies, of the copy
// of f as it was in the form given, kept when a version converted it.
func FormerCopy(f File, form int) string { return f.Name() + ".form-" + strconv.Itoa(form) }

// ReadCopy reads the confirmed copy of f; ok is false when there is none.
// Where the copy is of a newer form than this version reads, it is the one kept
// from before that conversion, if there is one.
func ReadCopy(lay layout.Layout, f File) (content []byte, ok bool, err error) {
	content, ok, err = fsx.ReadIfExists(filepath.Join(lay.Confirmed(), f.Name()))
	if !ok || err != nil {
		return nil, false, err
	}
	if form, ferr := FormatOf(content); ferr != nil || form <= FormatVersion {
		return content, true, nil
	}
	if former, has, ferr := fsx.ReadIfExists(filepath.Join(lay.Confirmed(), FormerCopy(f, FormatVersion))); has && ferr == nil {
		return former, true, nil
	}
	return content, true, nil
}

// Count is how many values a settings file writes, its form aside; 0 for one
// that does not read.
func Count(content []byte) int {
	items, err := scan(strings.TrimPrefix(string(content), byteOrderMark))
	if err != nil {
		return 0
	}
	n := 0
	for _, it := range items {
		if it.kind == itemKeyVal && it.key != "schema" {
			n++
		}
	}
	return n
}
