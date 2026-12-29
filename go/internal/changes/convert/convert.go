// Package convert brings the recorded changes, the confirmed copies of nestbox's
// settings files and what waits of a change to the form of this version.
package convert

import (
	"cmp"
	"encoding/json"
	"fmt"
	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/confirmed"
	"nestbox/internal/changes/stored"
	"nestbox/internal/core"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"slices"
	"strings"
)

// formerForm is the form that Changes converts from.
const formerForm = 1

// Changes brings what the changes hold of settings to the next form: the
// settings files' texts of the direct edits, one that still waits among them, and
// of the confirmed copies of before; the names and values of the keys in every
// change; and in every change, of whatever kind, the fields of its content and the
// list of what it writes, so that a waiting one applies what it said and a past
// one can be reverted. What a change was shown as stays, and is the one text that
// it has now.
//
// former gives the host whose settings they are.
func Changes(former func(decl.Conversion) (settings.Former, error)) decl.Converter {
	return decl.Converter{Format: store.FormatName, From: formerForm,
		Converts: []string{"changes.kind", "changes.lock", "changes.content", "changes.details", "changes.old_value", "changes.new_value",
			"changes.description", "changes.description_hash", "changes.statement",
			"changes_snapshots.content", "changes_applies.previous", "waits.data"},
		Run: func(c decl.Conversion) error {
			w, err := former(c)
			if err != nil {
				return err
			}
			x := host{w.Values(), w}
			for _, run := range []func(decl.Conversion) error{x.convertRecords, x.convertSnapshots, x.convertApplies} {
				if err := run(c); err != nil {
					return err
				}
			}
			return nil
		}}
}

// host is the host whose changes are converted: as a value that stands alone sees it,
// and all that its files in force take in.
type host struct{ w, inForce settings.Former }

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
func (x host) convertSnapshots(c decl.Conversion) error {
	const what = "changes_snapshots.content"
	keys, rows, err := textsOf(c, 2, `SELECT rowid, file, content FROM changes_snapshots`)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for i, r := range rows {
		f, _ := confirmed.FileNamed(r[0])
		b, _, err := x.w.Convert(f, []byte(r[1]))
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
func (x host) convertApplies(c decl.Conversion) error {
	keys, rows, err := textsOf(c, 1, `SELECT folder, previous FROM changes_applies`)
	if err != nil {
		return fmt.Errorf("changes_applies.previous: %w", err)
	}
	for i, r := range rows {
		var previous map[string]string
		if json.Unmarshal([]byte(r[0]), &previous) != nil {
			continue // it is read as none
		}
		b, _ := json.Marshal(x.previousNow(previous))
		if _, err := c.Tx().Exec(`UPDATE changes_applies SET previous = ? WHERE folder = ?`, string(b), keys[i]); err != nil {
			return fmt.Errorf("changes_applies.previous: %w", err)
		}
	}
	// The table is the core's; what an action holds is of the module that waits.
	if keys, rows, err = textsOf(c, 1, `SELECT rowid, data FROM waits WHERE module = ? AND name = ?`, stored.Module, stored.CallbackApplied); err != nil {
		return fmt.Errorf("waits.data: %w", err)
	}
	for i, r := range rows {
		var d stored.Applied
		if json.Unmarshal([]byte(r[0]), &d) != nil {
			continue
		}
		d.Previous = x.previousNow(d.Previous)
		b, _ := json.Marshal(d)
		if _, err := c.Tx().Exec(`UPDATE waits SET data = ? WHERE rowid = ?`, string(b), keys[i]); err != nil {
			return fmt.Errorf("waits.data: %w", err)
		}
	}
	return nil
}

func (x host) previousNow(previous map[string]string) map[string]string {
	if previous == nil {
		return nil
	}
	out := map[string]string{}
	for name, text := range previous {
		out[settings.NowNamed(name, formerForm)] = settings.NowWritten(name, text, formerForm)
	}
	return out
}

// recorded are the parts of a change's row that a conversion changes, with the
// change it undoes. Until it is converted, lock is a word for what is written;
// then it is the list of the change's targets.
type recorded struct{ lock, content, details, old, new, revertOf string }

// convertRecords brings every change to the fields of its kind and the keys in it
// to their names of now. The changes of other modules' kinds are converted here
// too, since they lie in one table.
func (x host) convertRecords(c decl.Conversion) error {
	keys, rows, err := textsOf(c, 11, `SELECT id, kind, lock, content, details, old_value, new_value, revert_of, description, statement, state, source FROM changes`)
	if err != nil {
		return fmt.Errorf("changes: %w", err)
	}
	of := map[string]recorded{}
	for i, r := range rows {
		of[fmt.Sprint(keys[i])] = recorded{r[1], r[2], r[3], r[4], r[5], r[6]}
	}
	for i, r := range rows {
		was := of[fmt.Sprint(keys[i])]
		x, waits := x, r[9] == string(confirm.Pending)
		if waits { // it is about the files that are there
			x.w = x.inForce
		}
		now, targets, lost := was, []confirm.Target(nil), []string(nil)
		switch r[0] {
		case stored.KindSetting:
			now, targets, lost = x.settingNow(was, waits)
		case stored.KindClaudeSetting:
			now, targets = claudeNow(was, of)
		case stored.KindMany:
			now, targets, lost = x.manyNow(was, waits)
		case stored.KindDirectEdit:
			now, targets, lost = x.directNow(was)
		case stored.KindFolderAdd, stored.KindFolderRemove, "folder_state", "folder_expiry":
			now, targets = folderNow(r[0], was)
		}
		kind := r[0]
		if kind == "restore" { // the kind has the name of its operation now
			kind = "backup_restore"
			now = restoreNow(was)
		}
		if targets == nil {
			targets = lockNow(was.lock)
		}
		now.lock = stored.AsJSON(targets)
		for _, text := range lost {
			c.Changed("changes.content", fmt.Sprint(keys[i]), text, waits && r[0] != stored.KindDirectEdit)
		}
		what, statement := textNow(r[7], r[8], waits && !ofTerminal(r[10]) && kind != stored.KindDirectEdit)
		if _, err := c.Tx().Exec(`UPDATE changes SET kind = ?, lock = ?, content = ?, details = ?, old_value = ?, new_value = ?,
			description = ?, description_hash = ?, statement = ? WHERE id = ?`,
			kind, now.lock, now.content, now.details, now.old, now.new, what, confirm.Hash(statement), statement, keys[i]); err != nil {
			return fmt.Errorf("changes: %w", err)
		}
	}
	return nil
}

// textNow gives the one line of a change and its one text, of the two texts that the
// former form had: description, in lines with a label, which a session was given to
// confirm, and statement, which a terminal asks about. shown says that the change
// waits for the yes to what a session was given: that text stays the one to confirm,
// so nobody says yes to another. Any other keeps the terminal's; one from before
// there was one has the description.
func textNow(description, statement string, shown bool) (what, text string) {
	for l := range strings.SplitSeq(description, "\n") {
		if s, ok := strings.CutPrefix(l, "Change: "); ok {
			// A Claude Code setting's changed lines came after a colon.
			what = strings.TrimSuffix(strings.TrimSpace(s), ":")
			break
		}
	}
	if shown || statement == "" {
		statement = strings.TrimRight(description, "\n")
	}
	return what, statement
}

// ofTerminal says whether a change was asked for at a terminal, by its source.
func ofTerminal(source string) bool {
	by, _, _ := strings.Cut(source, ", reverting ")
	return by == "terminal"
}

// lockNow is what a change writes that the former form named by one word: a kept
// item, a message, the files of a restore; else the word itself.
func lockNow(lock string) []confirm.Target {
	if id, ok := strings.CutPrefix(lock, "blocked.delete."); ok {
		return []confirm.Target{{File: "blocked/" + id}}
	}
	if id, ok := strings.CutPrefix(lock, "inbox:"); ok {
		return []confirm.Target{{File: "inbox/" + id}}
	}
	return []confirm.Target{{File: lock}}
}

// restoreNow parts what a restore held: what was asked for is its content, and the
// files that were found for it stand in the details.
func restoreNow(r recorded) recorded {
	var was struct {
		Request struct {
			AddressOrID string `json:"address_or_id"`
			Folder      string `json:"folder"`
			To          string `json:"to"`
		} `json:"request"`
	}
	var found map[string]json.RawMessage
	if json.Unmarshal([]byte(r.content), &was) != nil || json.Unmarshal([]byte(r.content), &found) != nil {
		return r
	}
	r.content = stored.AsJSON(struct {
		Session string `json:"session,omitempty"`
		Folder  string `json:"folder,omitempty"`
		To      string `json:"to,omitempty"`
	}{was.Request.AddressOrID, was.Request.Folder, was.Request.To})
	delete(found, "request")
	r.details = stored.AsJSON(found)
	return r
}

// folderNow converts a change of the folder list: every name of the folder in its
// content and details is folder now.
func folderNow(kind string, r recorded) (recorded, []confirm.Target) {
	var was struct {
		Path, Short, Name, State, At, Action, Source string
		Cancel, Now                                  bool
		Expires                                      json.RawMessage
	}
	if json.Unmarshal([]byte(r.content), &was) != nil {
		return r, nil
	}
	r.content = stored.AsJSON(struct { // in the order of each kind's own fields
		Path    string          `json:"path,omitempty"`
		Folder  string          `json:"folder,omitempty"`
		State   string          `json:"state,omitempty"`
		At      string          `json:"at,omitempty"`
		Action  string          `json:"action,omitempty"`
		Cancel  bool            `json:"cancel,omitempty"`
		Now     bool            `json:"now,omitempty"`
		Expires json.RawMessage `json:"expires,omitempty"`
		Source  string          `json:"source,omitempty"`
	}{was.Path, cmp.Or(was.Short, was.Name), was.State, was.At, was.Action, was.Cancel, was.Now, was.Expires, was.Source})
	file := settings.FoldersFile.Name()
	if kind == stored.KindFolderAdd {
		var d struct {
			Short      string          `json:"short"`
			Path       string          `json:"path"`
			TrustKey   string          `json:"trust_key"`
			CoversHome bool            `json:"covers_home"`
			Expires    json.RawMessage `json:"expires"`
			Resume     bool            `json:"resume"`
		}
		if json.Unmarshal([]byte(r.details), &d) == nil && d.Short != "" {
			r.details = stored.AsJSON(struct {
				Folder     string          `json:"folder"`
				Path       string          `json:"path"`
				TrustKey   string          `json:"trust_key"`
				CoversHome bool            `json:"covers_home,omitempty"`
				Expires    json.RawMessage `json:"expires,omitempty"`
				Resume     bool            `json:"resume,omitempty"`
			}{d.Short, d.Path, d.TrustKey, d.CoversHome, d.Expires, d.Resume})
		}
		if path, ok := strings.CutPrefix(r.lock, "folder-add:"); ok {
			return r, []confirm.Target{{File: file, Key: path}}
		}
		return r, nil
	}
	out := []confirm.Target{{File: file, Folder: was.Short}}
	if key := map[string]string{"folder_state": "state", "folder_expiry": "expires"}[kind]; key != "" {
		out = append(out, confirm.Target{File: file, Folder: was.Short, Key: key})
	}
	return r, out
}

// claudeNow converts a change of a Claude Code setting: its operation is the field
// that holds the value now. A revert, which held the write it undoes alone, says
// of which file it is too, as the change that it undoes does.
func claudeNow(r recorded, of map[string]recorded) (recorded, []confirm.Target) {
	type former struct {
		Target string             `json:"target"`
		Folder string             `json:"folder"`
		Path   string             `json:"key_path"`
		Op     string             `json:"op"`
		Value  json.RawMessage    `json:"value"`
		Revert *ccsettings.Record `json:"revert"`
	}
	var was former
	if json.Unmarshal([]byte(r.content), &was) != nil {
		return r, nil
	}
	cc := stored.Claude{Target: was.Target, Folder: was.Folder, Path: was.Path, Revert: was.Revert}
	switch {
	case was.Revert != nil:
		for from, n := r, 0; from.revertOf != "" && cc.Target == "" && n < len(of); n++ {
			from = of[from.revertOf]
			var first former
			_ = json.Unmarshal([]byte(from.content), &first)
			cc.Target, cc.Folder, cc.Path = first.Target, first.Folder, first.Path
		}
	case was.Op == "remove":
		cc.Remove = true
	case was.Op == "add":
		cc.Add = decl.Items{was.Value}
	case was.Op == "drop":
		cc.Drop = decl.Items{was.Value}
	default:
		cc.Value = was.Value
	}
	r.content = stored.AsJSON(cc)
	var rec ccsettings.Record
	_ = json.Unmarshal([]byte(r.details), &rec)
	key := cc.Path
	if len(rec.Path) > 0 {
		key = rec.Path.String()
	}
	return r, stored.ItemTargets(confirm.Target{File: strings.TrimPrefix(r.lock, "claude:"), Key: key}, append(slices.Clip(cc.Add), cc.Drop...))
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

func (x host) written(known, folder, text string) string { return x.w.Written(known, folder, text) }

// lostOf says what a change that waits and sets the key known to value for a folder
// cannot do any more.
func (x host) lostOf(known, value string) (out []string) {
	for _, l := range x.w.Lost(known, value) {
		out = append(out, "The change that waits, of "+settings.NowNamed(known, formerForm)+": "+l+".")
	}
	return out
}

func (x host) settingNow(r recorded, waits bool) (recorded, []confirm.Target, []string) {
	var targets []confirm.Target
	if parts := strings.SplitN(r.lock, ":", 4); len(parts) == 4 {
		f, _ := confirmed.FileNamed(parts[1])
		_, path := settings.PathOf(settings.NowNamed(settings.NameAt(f, parts[3]), formerForm))
		targets = []confirm.Target{{File: parts[1], Folder: parts[2], Key: path}}
	}
	var was struct {
		Key, Value, Folder string
		Now, Unset         bool
	}
	if json.Unmarshal([]byte(r.content), &was) != nil {
		return r, targets, nil // no version applies or reverts it
	}
	now, known := nameNow(was.Key, was.Folder)
	value := x.written(known, was.Folder, was.Value)
	if was.Unset {
		value = ""
	}
	r.old, r.new = x.written(known, was.Folder, r.old), x.written(known, was.Folder, r.new)
	sc := stored.PutBack(now, was.Folder, value)
	sc.Now = was.Now
	r.content = stored.AsJSON(sc)
	if !waits || was.Unset {
		return r, targets, nil
	}
	return r, targets, x.lostOf(known, was.Value)
}

// manyNow converts a change of several settings. What it lists for a reader names
// the keys as they are named now too, since its result is told by it.
func (x host) manyNow(r recorded, waits bool) (_ recorded, _ []confirm.Target, lost []string) {
	left := func(string) bool { return false } // the keys that are no part of it any more
	var a struct {
		Keys []struct {
			Key, Folder, Value string
			Old, Set           *string
		}
		Claude []struct {
			Folder          string
			Path            string `json:"key_path"`
			Value, Old, Set json.RawMessage
			Any             bool
		}
	}
	if json.Unmarshal([]byte(r.content), &a) == nil {
		now := stored.Many{Changes: []stored.Part{}}
		for _, e := range a.Keys {
			if !settings.Gone(e.Key, formerForm) || len(a.Claude) > 0 { // where nothing else is in it, it is refused with the reason
				left = func(key string) bool { return settings.Gone(key, formerForm) }
			}
		}
		for _, e := range a.Keys {
			if left(e.Key) {
				if waits {
					lost = append(lost, "The change that waits leaves "+e.Key+" out: "+settings.GoneNow(e.Key)+".")
				}
				continue
			}
			name, known := nameNow(e.Key, e.Folder)
			if waits {
				lost = append(lost, x.lostOf(known, e.Value)...)
			}
			p := stored.Part{Key: name, Folder: e.Folder, Value: stored.InJSON(x.written(known, e.Folder, e.Value)), Old: x.writtenAt(known, e.Folder, e.Old), Set: x.writtenAt(known, e.Folder, e.Set)}
			if e.Value == "" {
				p.Value, p.Remove = nil, true
			}
			now.Changes = append(now.Changes, p)
		}
		for _, e := range a.Claude {
			cc := stored.Part{Folder: e.Folder}.Claude()
			p := stored.Part{Target: cc.Target, Folder: cc.Folder, Path: e.Path, Value: e.Value, Remove: len(e.Value) == 0, Old: e.Old, Any: e.Any, Set: e.Set}
			if !e.Any && len(e.Old) == 0 { // the place was to hold nothing
				p.Old = json.RawMessage("null")
			}
			now.Changes = append(now.Changes, p)
		}
		r.content = stored.AsJSON(now)
	}
	var d stored.ManyDetails
	if json.Unmarshal([]byte(r.details), &d) != nil {
		return r, []confirm.Target{}, lost
	}
	was := stored.AsJSON(d)
	// A setting that is gone is no part of the change any more: the rest applies, and
	// can be reverted.
	d.Keys = slices.DeleteFunc(d.Keys, func(k stored.KeyChange) bool { return left(k.Name) })
	d.Rows = slices.DeleteFunc(d.Rows, func(row stored.Row) bool { return left(row.Key) })
	if len(d.Keys) == 1 { // the values stand in the row where there is one
		r.old, r.new = x.written(d.Keys[0].Name, d.Keys[0].Folder, r.old), x.written(d.Keys[0].Name, d.Keys[0].Folder, r.new)
	}
	for i, k := range d.Keys {
		d.Keys[i] = x.keyNow(k)
	}
	for i, row := range d.Rows {
		if slices.ContainsFunc(d.Claude, func(w stored.ClaudeWrite) bool { return w.Folder == row.Folder && w.Record.Path.String() == row.Key }) {
			continue
		}
		d.Rows[i].Key, d.Rows[i].Old, d.Rows[i].New = settings.NowNamed(row.Key, formerForm), x.cellNow(row.Key, row.Old), x.cellNow(row.Key, row.New)
	}
	if now := stored.AsJSON(d); now != was {
		r.details = now
	}
	targets := []confirm.Target{}
	for _, k := range d.Keys {
		f, _ := settings.PathOf(k.Name)
		targets = append(targets, confirm.Target{File: f.Name(), Folder: k.Folder, Key: k.Path})
	}
	for _, w := range d.Claude {
		targets = append(targets, confirm.Target{File: w.Record.File, Key: w.Record.Path.String()})
	}
	return r, targets, lost
}

func (x host) writtenAt(known, folder string, text *string) json.RawMessage {
	if text == nil {
		return nil
	}
	return stored.InJSON(x.written(known, folder, *text))
}

// cellNow is a value as a table shows it, with what is said of it in brackets.
func (x host) cellNow(known, cell string) string {
	value, more, said := strings.Cut(cell, " (")
	if value = x.written(known, "", value); said {
		value += " (" + more
	}
	return value
}

func (x host) keyNow(k stored.KeyChange) stored.KeyChange {
	if k.Name == "" {
		return k
	}
	now := settings.NowNamed(k.Name, formerForm)
	if now != k.Name {
		_, k.Path = settings.PathOf(now)
	}
	k.Old, k.New, k.Name = x.written(k.Name, k.Folder, k.Old), x.written(k.Name, k.Folder, k.New), now
	return k
}

// directNow converts a direct edit: the file's text with its hash, and the keys
// that it changes or puts back. Those are what a comparison of the converted
// texts gives, so an edit that waits is known again. It gives what of the edit
// could not be kept as well.
func (x host) directNow(r recorded) (recorded, []confirm.Target, []string) {
	var dc stored.Direct
	file, hand := strings.CutPrefix(r.lock, "direct_edit:")
	targets := []confirm.Target{{File: file}}
	if err := json.Unmarshal([]byte(r.content), &dc); err != nil {
		return r, targets, []string{stays(err)}
	}
	f, _ := confirmed.FileNamed(dc.File)
	was := stored.AsJSON(dc)
	var lost, left []string
	if dc.Content != "" { // the revert of an edit holds its keys alone
		b, _, err := x.w.Convert(f, []byte(dc.Content))
		if err != nil {
			lost = append(lost, stays(err))
		} else {
			dc.Content, dc.Hash = string(b), stored.HashOf(b)
		}
	}
	if dc.Revert != nil {
		dc.Revert.Keys, left = x.keysNow(f, dc.Revert.Keys)
	}
	if now := stored.AsJSON(dc); now != was {
		r.content = now
	}
	if !hand && dc.Revert != nil {
		targets = stored.RevertTargets(strings.TrimPrefix(r.lock, "direct_edit_revert:"), f, dc.Revert)
	}
	var d stored.DirectDetails
	if json.Unmarshal([]byte(r.details), &d) != nil || d.Keys == nil {
		return r, targets, append(lost, left...)
	}
	if len(d.Keys) == 1 {
		r.old, r.new = x.written(d.Keys[0].Name, d.Keys[0].Folder, r.old), x.written(d.Keys[0].Name, d.Keys[0].Folder, r.new)
	}
	keys, more := x.keysNow(f, d.Keys)
	for _, text := range more { // a revert holds a key twice: to put it back, and as it changes
		if !slices.Contains(left, text) {
			left = append(left, text)
		}
	}
	lost = append(lost, left...)
	if slices.Equal(keys, d.Keys) {
		return r, targets, lost
	}
	d.Keys, d.Changes = keys, []string{}
	for _, k := range keys {
		d.Changes = append(d.Changes, settings.Change{File: f, Folder: k.Folder, Path: k.Path, Old: k.Old, New: k.New}.String())
	}
	r.details = stored.AsJSON(d)
	return r, targets, lost
}

// keysNow are the keys of an edit of f as they are named and written now, in the
// order of a comparison: by their paths, folder by folder. A key that the edit
// changed under both its names is one now, and of its values that of the former
// name was in force. One changed under the later name alone is left out, and left
// says so: that had no effect, and what has the name now is another value, which
// undoing the edit must not touch. One whose value is written alike before and
// after is no change any more.
func (x host) keysNow(f settings.File, keys []stored.KeyChange) (out []stored.KeyChange, left []string) {
	out = []stored.KeyChange{}
	for _, k := range keys {
		if settings.Gone(k.Name, formerForm) {
			left = append(left, k.Name+" is no longer a setting and is left out of the edit.")
			continue
		}
		n := x.keyNow(k)
		if k.Name == "" {
			former := settings.GivenTo(f, k.Path, formerForm)
			now := settings.NowNamed(former, formerForm)
			both := settings.NameAt(f, k.Path) == now && slices.ContainsFunc(keys, func(o stored.KeyChange) bool { return o.Folder == k.Folder && o.Name == former })
			if former != "" && !both {
				left = append(left, fmt.Sprintf("%s, which had no effect, is left out of the edit: %s has the name %s now.",
					settings.NameAt(f, k.Path), former, now))
				continue
			}
		}
		i := slices.IndexFunc(out, func(o stored.KeyChange) bool { return o.Folder == n.Folder && o.Path == n.Path })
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
	out = slices.DeleteFunc(out, func(k stored.KeyChange) bool { return k.Old == k.New })
	for from := 0; from < len(out); {
		to := from + 1
		for to < len(out) && out[to].Folder == out[from].Folder {
			to++
		}
		slices.SortStableFunc(out[from:to], func(a, b stored.KeyChange) int { return strings.Compare(a.Path, b.Path) })
		from = to
	}
	return out, left
}
