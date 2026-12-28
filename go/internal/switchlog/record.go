package switchlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// opConvert is the operation of a conversion's lines in the log of the
// switches, whose cid is the id of the switch.
const opConvert = "switch.convert"

// Line is one line of what a conversion did: how many entries a table or a
// file had, or one entry that could not be kept as it was.
type Line struct {
	At      time.Time
	Version string // the nestbox that converted
	What    string // the table, the file or the column
	Entries int    // of a line that counts
	Entry   string // the entry that could not be kept as it was; "" where the line counts or is about the whole
	Text    string // what became of it, as a sentence; "" on a line that counts
	Tell    bool   // the user is to know it
}

// records collects log records as the lines of a file.
type records struct{ bytes.Buffer }

func (r *records) Write(rec logx.Record) { r.Buffer.Write(logx.Encode(rec)) }

// WriteRecord adds the lines of one conversion, made by the nestbox version in
// the switch id, to the log of the switches. The log holds the last two
// conversions, those of one switch being one, with whatever was written since
// the earlier of them began; what is older goes. The file is replaced in one
// step, so nobody else keeps it open.
func WriteRecord(lay layout.Layout, clk clock.Clock, id, version string, lines []Line) error {
	was, _, err := fsx.ReadIfExists(lay.SwitchLog())
	if err != nil {
		return err
	}
	var out records
	out.Buffer.Write(sincePrevious(was, id))
	log := logx.New(&out, clk, nil, "switch").WithCID(id)
	for _, l := range lines {
		if l.Text == "" {
			log.Info(opConvert, "converted", "what", l.What, "entries", l.Entries, "version", version)
			continue
		}
		log.Info(opConvert, "not kept as it was", "what", l.What, "entry", l.Entry, "text", l.Text, "tell", l.Tell, "version", version)
	}
	if err := fsx.EnsureDir(filepath.Dir(lay.SwitchLog())); err != nil {
		return err
	}
	return fsx.WriteFile(lay.SwitchLog(), out.Bytes(), layout.FileMode)
}

// sincePrevious is the log from the first line of the last conversion of a
// switch other than id on; all of it when there is none.
func sincePrevious(log []byte, id string) []byte {
	starts := map[string]int{} // the switch -> where its first line is
	previous, at := "", 0
	for line := range bytes.Lines(log) {
		if r, err := logx.Decode(line); err == nil && r.CID != "" {
			if _, seen := starts[r.CID]; !seen {
				starts[r.CID] = at
			}
			if r.Op == opConvert && r.CID != id {
				previous = r.CID
			}
		}
		at += len(line)
	}
	if previous == "" {
		return log
	}
	return log[starts[previous]:]
}

// ReadRecord gives the lines that the conversions of the switch id wrote, in
// their order; none where nothing was converted. A line that cannot be read is
// passed over.
func ReadRecord(lay layout.Layout, id string) ([]Line, error) {
	b, _, err := fsx.ReadIfExists(lay.SwitchLog())
	var out []Line
	for line := range bytes.Lines(b) {
		r, err := logx.Decode(line)
		if err != nil || r.CID != id || r.Op != opConvert {
			continue
		}
		n, _ := strconv.Atoi(r.Attr("entries"))
		out = append(out, Line{At: r.T, Version: r.Attr("version"), What: r.Attr("what"), Entries: n, Entry: r.Attr("entry"),
			Text: r.Attr("text"), Tell: r.Attr("tell") == "true"})
	}
	return out, err
}

// LastConversion gives the switch whose conversion wrote to the log last and all
// that its conversions wrote; "" where nothing was converted.
func LastConversion(lay layout.Layout) (id string, lines []Line, err error) {
	b, _, err := fsx.ReadIfExists(lay.SwitchLog())
	if err != nil {
		return "", nil, err
	}
	for line := range bytes.Lines(b) {
		if r, err := logx.Decode(line); err == nil && r.Op == opConvert && r.CID != "" {
			id = r.CID
		}
	}
	if id != "" {
		lines, err = ReadRecord(lay, id)
	}
	return id, lines, err
}

// Told are the lines the user is to know.
func Told(lines []Line) []Line {
	return slices.DeleteFunc(slices.Clone(lines), func(l Line) bool { return !l.Tell })
}

// Formats declares the two files of a switch that other versions read.
func Formats() []decl.Format {
	return []decl.Format{
		{Name: "switch", Label: "the record of the last switch of versions", Where: "state/switch.json", Writes: JournalSchema, Reads: JournalSchema, Look: func(data string) (decl.Found, error) {
			return schemaIn(layout.Layout{Data: data}.SwitchJournal())
		}},
		{Name: "backup_set", Label: "the lists of the saved data", Where: "state/backups/set-*/" + listName, Writes: ListSchema, Reads: ListSchema, Look: lookSets},
	}
}

// schemaIn finds the form a file of these states.
func schemaIn(path string) (decl.Found, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return decl.Found{}, nil
	}
	if err != nil {
		return decl.Found{}, err
	}
	var v struct {
		Schema int `json:"schema"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return decl.Found{}, err
	}
	return decl.Found{Present: true, Form: v.Schema}, nil
}

// lookSets finds the highest form among the lists of the sets.
func lookSets(data string) (decl.Found, error) {
	lay := layout.Layout{Data: data}
	names, err := setNames(lay)
	var out decl.Found
	for _, n := range names {
		f, ferr := schemaIn(filepath.Join(lay.BackupSet(n), listName))
		err = errors.Join(err, ferr)
		if f.Present && (!out.Present || f.Form > out.Form) {
			out = f
		}
	}
	return out, err
}
