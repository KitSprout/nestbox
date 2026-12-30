package switchlog

import (
	"bytes"
	"context"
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

// The operations of the other lines: how far a switch is, an attempt that failed,
// and its end. What reads the conversions passes them over.
const (
	opStage = "switch.stage"
	opFail  = "switch.fail"
	opEnd   = "switch.end"
)

// NoteStage adds to the log of the switches that the stage of j begins.
func NoteStage(lay layout.Layout, clk clock.Clock, j *Journal) error {
	return note(lay, clk, j, func(log *logx.Logger) {
		log.Info(opStage, "a stage begins", "stage", j.Stage, "kind", j.Kind, "caller", j.Caller, "from", j.From, "to", j.To)
	})
}

// NoteFailure adds that an attempt at a stage of j failed as f says.
func NoteFailure(lay layout.Layout, clk clock.Clock, j *Journal, f Failure) error {
	return note(lay, clk, j, func(log *logx.Logger) {
		log.Warn(opFail, f.Code, "an attempt failed", "stage", f.Stage, "attempts", j.Trial.Attempts, "detail", f.Detail, "to", j.To)
	})
}

// NoteEnd adds how j ended.
func NoteEnd(lay layout.Layout, clk clock.Clock, j *Journal) error {
	return note(lay, clk, j, func(log *logx.Logger) {
		log.Info(opEnd, "the switch ended", "outcome", j.Result.Outcome, "stage", j.Result.Stage, "why", j.Result.Code, "detail", j.Result.Detail,
			"from", j.From, "to", j.To)
	})
}

// logLockWait is how long a writer of the log waits for another one; a variable for
// the tests.
var logLockWait = 2 * time.Second

// lockLog keeps other writers of the log away, since each reads the whole and replaces
// it: the driver notes the end of a switch while the new warden adds what it did after
// the conversion. One that does not get the lock in time writes all the same.
func lockLog(lay layout.Layout) (release func()) {
	dir := filepath.Dir(lay.SwitchLog()) // itself: a lock's file would be left by a switch that goes back
	if fsx.EnsureDir(dir) != nil {
		return func() {} // the write says why
	}
	release, err := fsx.LockFolderWithin(context.Background(), clock.Real(), dir, logLockWait)
	if err != nil {
		return func() {}
	}
	return release
}

// note adds what say logs for the switch j to the log of the switches.
func note(lay layout.Layout, clk clock.Clock, j *Journal, say func(*logx.Logger)) error {
	defer lockLog(lay)()
	was, _, err := fsx.ReadIfExists(lay.SwitchLog())
	if err != nil {
		return err
	}
	var out records
	out.Buffer.Write(was)
	say(logx.New(&out, clk, nil, "switch").WithCID(j.ID))
	return writeLog(lay, &out)
}

func writeLog(lay layout.Layout, out *records) error {
	if err := fsx.EnsureDir(filepath.Dir(lay.SwitchLog())); err != nil {
		return err
	}
	return fsx.WriteFile(lay.SwitchLog(), out.Bytes(), layout.FileMode)
}

// WriteRecord adds the lines of one conversion, made by the nestbox version in
// the switch id, to the log of the switches. The log holds the last two
// conversions, those of one switch being one, with whatever was written since
// the earlier of them began; what is older goes. The file is replaced in one
// step, so nobody else keeps it open.
func WriteRecord(lay layout.Layout, clk clock.Clock, id, version string, lines []Line) error {
	defer lockLog(lay)()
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
	return writeLog(lay, &out)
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

// LoggedEnd is how the switch id ended, as its keeper noted it in the log of the switches,
// for one whose journal another switch has replaced: with its versions, its last stage and
// its result alone. nil where the log does not have it.
func LoggedEnd(lay layout.Layout, id string) (*Journal, error) {
	b, _, err := fsx.ReadIfExists(lay.SwitchLog())
	var out *Journal
	for line := range bytes.Lines(b) {
		if r, err := logx.Decode(line); err == nil && r.CID == id && r.Op == opEnd {
			out = &Journal{ID: id, From: r.Attr("from"), To: r.Attr("to"), Stage: r.Attr("stage"),
				Result: &Result{Outcome: r.Attr("outcome"), Stage: r.Attr("stage"), Code: r.Attr("why"), Detail: r.Attr("detail"), At: At(r.T)}}
		}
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

// OnCommands is, in Line.What, what a command does otherwise from now on.
const OnCommands = "commands"

// Told are the lines the user is to know, those on commands first: who types one as before
// can do harm, and of many lines only the first are shown.
func Told(lines []Line) []Line {
	told := slices.DeleteFunc(slices.Clone(lines), func(l Line) bool { return !l.Tell })
	slices.SortStableFunc(told, func(a, b Line) int {
		switch on := a.What == OnCommands; {
		case on == (b.What == OnCommands):
			return 0
		case on:
			return -1
		}
		return 1
	})
	return told
}

// FormatSet is the name of the format of a set's list, which goes with its set.
const FormatSet = "backup_set"

// Formats declares the two files of a switch that other versions read.
func Formats() []decl.Format {
	return []decl.Format{
		{Name: "switch", Label: "the record of the last switch of versions", Where: "state/switch.json", Writes: JournalSchema, Reads: JournalSchema, Look: func(data string) (decl.Found, error) {
			return schemaIn(layout.Layout{Data: data}.SwitchJournal())
		}},
		{Name: FormatSet, Label: "the lists of the saved data", Where: "state/backups/set-*/" + listName, Writes: ListSchema, Reads: ListSchema, Look: lookSets},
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
	names, err := SetNames(lay)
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
