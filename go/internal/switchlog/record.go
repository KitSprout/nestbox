package switchlog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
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

// WriteRecord adds the lines of one conversion, made by the nestbox version in
// the switch id, to the log of the switches.
func WriteRecord(lay layout.Layout, clk clock.Clock, id, version string, lines []Line) error {
	sink, err := logx.OpenFile(lay.SwitchLog(), clk, 0)
	if err != nil {
		return err
	}
	defer sink.Close()
	log := logx.New(sink, clk, nil, "switch").WithCID(id)
	for _, l := range lines {
		if l.Text == "" {
			log.Info(opConvert, "converted", "what", l.What, "entries", l.Entries, "version", version)
			continue
		}
		log.Info(opConvert, "not kept as it was", "what", l.What, "entry", l.Entry, "text", l.Text, "tell", l.Tell, "version", version)
	}
	return sink.Err()
}

// ReadRecord gives the lines that the conversions of the switch id wrote, in
// their order; none where nothing was converted or the log is gone. A line
// that cannot be read is passed over.
func ReadRecord(lay layout.Layout, id string) ([]Line, error) {
	// The sweep may have set a full log aside meanwhile, under the same name
	// with its time; the times sort before the log in use.
	files, _ := filepath.Glob(strings.TrimSuffix(lay.SwitchLog(), ".jsonl") + "-*.jsonl")
	slices.Sort(files)
	var out []Line
	for _, path := range append(files, lay.SwitchLog()) {
		b, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(nil, len(b)+1)
		for sc.Scan() {
			r, err := logx.Decode(sc.Bytes())
			if err != nil || r.CID != id || r.Op != opConvert {
				continue
			}
			n, _ := strconv.Atoi(r.Attr("entries"))
			out = append(out, Line{At: r.T, Version: r.Attr("version"), What: r.Attr("what"), Entries: n, Entry: r.Attr("entry"),
				Text: r.Attr("text"), Tell: r.Attr("tell") == "true"})
		}
	}
	return out, nil
}

// Told are the lines the user is to know.
func Told(lines []Line) []Line {
	return slices.DeleteFunc(slices.Clone(lines), func(l Line) bool { return !l.Tell })
}

// Formats declares the two files of a switch that other versions read.
func Formats() []decl.Format {
	return []decl.Format{
		{Name: "switch", Where: "state/switch.json", Writes: JournalSchema, Reads: JournalSchema, Look: func(data string) (decl.Found, error) {
			return schemaIn(layout.Layout{Data: data}.SwitchJournal())
		}},
		{Name: "backup_set", Where: "state/backups/set-*/" + listName, Writes: ListSchema, Reads: ListSchema, Look: lookSets},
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
