package changes

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/changes/confirmed"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// formerForm is the form that convertChanges converts from.
const formerForm = 1

// convertChanges brings what the changes hold of settings to the next form: the
// settings files' texts of the direct edits, one that still waits among them, and
// of the confirmed copies of before; and the names and values of the keys in every
// change, so that a waiting one applies and a past one can be reverted. What a
// change was shown as stays. A change's target names no key.
var convertChanges = decl.Converter{Format: store.FormatName, From: formerForm,
	Converts: []string{"changes.lock", "changes.content", "changes.details", "changes.old_value", "changes.new_value",
		"changes_snapshots.content", "changes_applies.previous", "waits.data"},
	Run: func(c decl.Conversion) error {
		for _, run := range []func(decl.Conversion) error{convertRecords, convertSnapshots, convertApplies} {
			if err := run(c); err != nil {
				return err
			}
		}
		return nil
	}}

// textsOf are the rows that a query gives, each a key and texts.
func textsOf(c decl.Conversion, n int, query string, args ...any) (keys []any, rows [][]string, err error) {
	q, err := c.Tx().Query(query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer q.Close()
	for q.Next() {
		var key any
		row := make([]string, n)
		into := []any{&key}
		for i := range row {
			into = append(into, &row[i])
		}
		if err := q.Scan(into...); err != nil {
			return nil, nil, err
		}
		keys, rows = append(keys, key), append(rows, row)
	}
	return keys, rows, q.Err()
}

// convertSnapshots brings the confirmed copies of before to the next form. One
// that does not read stays as it is and is recorded.
func convertSnapshots(c decl.Conversion) error {
	const what = "changes_snapshots.content"
	keys, rows, err := textsOf(c, 2, `SELECT rowid, file, content FROM changes_snapshots`)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for i, r := range rows {
		f, _ := confirmed.FileNamed(r[0])
		b, _, err := settings.Convert(f, []byte(r[1]), formerForm)
		if err != nil {
			c.Changed(what, fmt.Sprint(keys[i]), stays(err), false)
			continue
		}
		if _, err := c.Tx().Exec(`UPDATE changes_snapshots SET content = ? WHERE rowid = ?`, string(b), keys[i]); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	return nil
}

func stays(err error) string {
	return "Its settings file does not read and stays in the former form: " + err.Error() + "."
}

// convertApplies names the start options anew that are put back when a service
// does not start with its new ones: those of the changes being watched, and those
// of the actions that wait for an idle service.
func convertApplies(c decl.Conversion) error {
	keys, rows, err := textsOf(c, 1, `SELECT folder, previous FROM changes_applies`)
	if err != nil {
		return fmt.Errorf("changes_applies.previous: %w", err)
	}
	for i, r := range rows {
		var previous map[string]string
		if json.Unmarshal([]byte(r[0]), &previous) != nil {
			continue // it is read as none
		}
		b, _ := json.Marshal(previousNow(previous))
		if _, err := c.Tx().Exec(`UPDATE changes_applies SET previous = ? WHERE folder = ?`, string(b), keys[i]); err != nil {
			return fmt.Errorf("changes_applies.previous: %w", err)
		}
	}
	// The table is the core's; what an action holds is of the module that waits.
	if keys, rows, err = textsOf(c, 1, `SELECT rowid, data FROM waits WHERE module = ? AND name = ?`, Name, callbackApplied); err != nil {
		return fmt.Errorf("waits.data: %w", err)
	}
	for i, r := range rows {
		var d appliedData
		if json.Unmarshal([]byte(r[0]), &d) != nil {
			continue
		}
		d.Previous = previousNow(d.Previous)
		b, _ := json.Marshal(d)
		if _, err := c.Tx().Exec(`UPDATE waits SET data = ? WHERE rowid = ?`, string(b), keys[i]); err != nil {
			return fmt.Errorf("waits.data: %w", err)
		}
	}
	return nil
}

func previousNow(previous map[string]string) map[string]string {
	if previous == nil {
		return nil
	}
	out := map[string]string{}
	for name, text := range previous {
		out[settings.NowNamed(name, formerForm)] = settings.NowWritten(name, text, formerForm)
	}
	return out
}

// recorded are the parts of a change's row that hold keys and their values.
type recorded struct{ lock, content, details, old, new string }

// convertRecords names the keys anew in every change. A change of Claude Code's
// settings, of the folders or of anything else holds none.
func convertRecords(c decl.Conversion) error {
	keys, rows, err := textsOf(c, 6, `SELECT id, kind, lock, content, details, old_value, new_value FROM changes WHERE kind IN (?, ?, ?)`,
		KindSetting, KindMany, KindDirectEdit)
	if err != nil {
		return fmt.Errorf("changes: %w", err)
	}
	for i, r := range rows {
		was := recorded{r[1], r[2], r[3], r[4], r[5]}
		now, lost := map[string]func(recorded) (recorded, []string){KindSetting: settingNow, KindMany: manyNow, KindDirectEdit: directNow}[r[0]](was)
		for _, text := range lost {
			c.Changed("changes.content", fmt.Sprint(keys[i]), text, false)
		}
		if now == was {
			continue
		}
		if _, err := c.Tx().Exec(`UPDATE changes SET lock = ?, content = ?, details = ?, old_value = ?, new_value = ? WHERE id = ?`,
			now.lock, now.content, now.details, now.old, now.new, keys[i]); err != nil {
			return fmt.Errorf("changes: %w", err)
		}
	}
	return nil
}

// nameNow is the key that a change names as key for a folder: the name that the
// next form has for it, and the full name it was known by. The entry's keys can be
// named as a folder's, with the entry as the folder.
func nameNow(key, folder string) (now, known string) {
	if rest, ok := strings.CutPrefix(key, "folder."); ok && folder == core.EntryFolder {
		known = "entry." + rest
		return "folder." + strings.TrimPrefix(settings.NowNamed(known, formerForm), "entry."), known
	}
	return settings.NowNamed(key, formerForm), key
}

func written(known, text string) string { return settings.NowWritten(known, text, formerForm) }

func settingNow(r recorded) (recorded, []string) {
	var sc settingContent
	if json.Unmarshal([]byte(r.content), &sc) != nil {
		return r, nil // no version applies or reverts it
	}
	now, known := nameNow(sc.Key, sc.Folder)
	value := written(known, sc.Value)
	r.old, r.new = written(known, r.old), written(known, r.new)
	if now == sc.Key && value == sc.Value {
		return r, nil
	}
	sc.Key, sc.Value = now, value
	r.content = asJSON(sc)
	f, path := settings.PathOf(known)
	folder := ""
	if f == settings.FoldersFile {
		folder = sc.Folder
	}
	if r.lock == settingLock(f, folder, path) {
		_, path = settings.PathOf(settings.NowNamed(known, formerForm))
		r.lock = settingLock(f, folder, path)
	}
	return r, nil
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// manyNow converts a change of several settings. What it lists for a reader names
// the keys as they are named now too, since its result is told by it.
func manyNow(r recorded) (recorded, []string) {
	var a SaveArgs
	if json.Unmarshal([]byte(r.content), &a) == nil && len(a.Keys) > 0 {
		changed := false
		for i, e := range a.Keys {
			now, known := nameNow(e.Key, e.Folder)
			n := KeyEdit{Key: now, Folder: e.Folder, Value: written(known, e.Value), Old: writtenAt(known, e.Old), Set: writtenAt(known, e.Set)}
			changed = changed || asJSON(n) != asJSON(e)
			a.Keys[i] = n
		}
		if changed {
			r.content = asJSON(a)
		}
	}
	var d manyDetails
	if json.Unmarshal([]byte(r.details), &d) != nil {
		return r, nil
	}
	was := asJSON(d)
	if len(d.Keys) == 1 { // the values stand in the row where there is one
		r.old, r.new = written(d.Keys[0].Name, r.old), written(d.Keys[0].Name, r.new)
	}
	for i, k := range d.Keys {
		d.Keys[i] = keyNow(k)
	}
	for i, row := range d.Rows {
		if slices.ContainsFunc(d.Claude, func(w claudeWrite) bool { return w.Folder == row.Folder && w.Record.Path.String() == row.Key }) {
			continue
		}
		d.Rows[i].Key, d.Rows[i].Old, d.Rows[i].New = settings.NowNamed(row.Key, formerForm), cellNow(row.Key, row.Old), cellNow(row.Key, row.New)
	}
	if now := asJSON(d); now != was {
		r.details = now
	}
	return r, nil
}

func writtenAt(known string, text *string) *string {
	if text == nil {
		return nil
	}
	out := written(known, *text)
	return &out
}

// cellNow is a value as a table shows it, with what is said of it in brackets.
func cellNow(known, cell string) string {
	value, more, said := strings.Cut(cell, " (")
	if value = written(known, value); said {
		value += " (" + more
	}
	return value
}

func keyNow(k keyChange) keyChange {
	if k.Name == "" {
		return k
	}
	now := settings.NowNamed(k.Name, formerForm)
	if now != k.Name {
		_, k.Path = settings.PathOf(now)
	}
	k.Old, k.New, k.Name = written(k.Name, k.Old), written(k.Name, k.New), now
	return k
}

// directNow converts a direct edit: the file's text with its hash, and the keys
// that it changes or puts back. Those are what a comparison of the converted
// texts gives, so an edit that waits is known again. It gives what of the edit
// could not be kept as well.
func directNow(r recorded) (recorded, []string) {
	var dc directContent
	if err := json.Unmarshal([]byte(r.content), &dc); err != nil {
		return r, []string{stays(err)}
	}
	f, _ := confirmed.FileNamed(dc.File)
	was := asJSON(dc)
	var lost, left []string
	if dc.Content != "" { // the revert of an edit holds its keys alone
		b, _, err := settings.Convert(f, []byte(dc.Content), formerForm)
		if err != nil {
			lost = append(lost, stays(err))
		} else {
			dc.Content, dc.Hash = string(b), hashOf(b)
		}
	}
	if dc.Revert != nil {
		dc.Revert.Keys, left = keysNow(f, dc.Revert.Keys)
	}
	if now := asJSON(dc); now != was {
		r.content = now
	}
	var d directDetails
	if json.Unmarshal([]byte(r.details), &d) != nil || d.Keys == nil {
		return r, append(lost, left...)
	}
	if len(d.Keys) == 1 {
		r.old, r.new = written(d.Keys[0].Name, r.old), written(d.Keys[0].Name, r.new)
	}
	keys, more := keysNow(f, d.Keys)
	for _, text := range more { // a revert holds a key twice: to put it back, and as it changes
		if !slices.Contains(left, text) {
			left = append(left, text)
		}
	}
	lost = append(lost, left...)
	if slices.Equal(keys, d.Keys) {
		return r, lost
	}
	d.Keys, d.Changes = keys, []string{}
	for _, k := range keys {
		d.Changes = append(d.Changes, settings.Change{File: f, Folder: k.Folder, Path: k.Path, Old: k.Old, New: k.New}.String())
	}
	r.details = asJSON(d)
	return r, lost
}

// keysNow are the keys of an edit of f as they are named and written now, in the
// order of a comparison: by their paths, folder by folder. A key that the edit
// changed under both its names is one now, and of its values that of the former
// name was in force. One changed under the later name alone is left out, and left
// says so: that had no effect, and what has the name now is another value, which
// undoing the edit must not touch. One whose value is written alike before and
// after is no change any more.
func keysNow(f settings.File, keys []keyChange) (out []keyChange, left []string) {
	out = []keyChange{}
	for _, k := range keys {
		n := keyNow(k)
		if k.Name == "" {
			former := settings.GivenTo(f, k.Path, formerForm)
			now := settings.NowNamed(former, formerForm)
			both := settings.NameAt(f, k.Path) == now && slices.ContainsFunc(keys, func(o keyChange) bool { return o.Folder == k.Folder && o.Name == former })
			if former != "" && !both {
				left = append(left, fmt.Sprintf("%s, which had no effect, is left out of the edit: %s has the name %s now.",
					settings.NameAt(f, k.Path), former, now))
				continue
			}
		}
		i := slices.IndexFunc(out, func(o keyChange) bool { return o.Folder == n.Folder && o.Path == n.Path })
		if i < 0 {
			out = append(out, n)
			continue
		}
		in, other := out[i], n // the one that was in force, and the one nestbox did not know
		if in.Name == "" {
			in, other = other, in
		}
		in.Old, in.New = cmp.Or(in.Old, other.Old), cmp.Or(in.New, other.New)
		out[i] = in
	}
	out = slices.DeleteFunc(out, func(k keyChange) bool { return k.Old == k.New })
	for from := 0; from < len(out); {
		to := from + 1
		for to < len(out) && out[to].Folder == out[from].Folder {
			to++
		}
		slices.SortStableFunc(out[from:to], func(a, b keyChange) int { return strings.Compare(a.Path, b.Path) })
		from = to
	}
	return out, left
}
