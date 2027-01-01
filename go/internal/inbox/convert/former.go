package convert

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/pattern"
	"nestbox/internal/settings"
)

// OwnTable is the table of the first form with what sessions had come into them beside
// their folder's list. It goes with the conversion of the database.
const OwnTable = "inbox_subscriptions"

// Former is the host whose settings are converted, as its files in force and its
// database say it, and what there is to tell of that. It is the same whoever asks and
// however far a conversion that was cut off had come: a file that is converted already
// is read as it was kept.
func Former(c decl.Conversion) (settings.Former, []settings.Note, error) {
	files := map[settings.File][]byte{}
	for _, f := range []settings.File{settings.HostFile, settings.FoldersFile} {
		for _, p := range []string{"state/confirmed/" + f.Name(), "state/confirmed/" + settings.FormerCopy(f, formerForm), "config/" + f.Name()} {
			b, ok, err := c.Read(p)
			if err != nil {
				return settings.Former{}, nil, err
			}
			if form, ferr := settings.FormatOf(b); ok && ferr == nil && form <= formerForm {
				files[f] = b
				break
			}
		}
	}
	if c.Tx() == nil { // no database to ask
		w, notes := settings.FormerHost(files, nil, nil)
		return w, notes, nil
	}
	x := &run{c: c, tx: c.Tx()}
	sender, err := x.senders()
	if err != nil {
		return settings.Former{}, nil, fmt.Errorf("the senders in the lists: %w", err)
	}
	own, err := x.ownLists()
	if err != nil {
		return settings.Former{}, nil, fmt.Errorf("the sessions' own lists: %w", err)
	}
	w, notes := settings.FormerHost(files, own, sender)
	return w, notes, nil
}

var shortName = pattern.Late(`^[a-z0-9][a-z0-9-]{0,34}$`)

// senders gives the name that a sender in a list has now: a list could name a session
// by its id and an extension by its name alone. A name that can be a folder's stays,
// also while no folder has it.
func (x *run) senders() (func(string) string, error) {
	addresses, err := x.pairs(`SELECT id, address FROM sessions`)
	if err != nil {
		return nil, err
	}
	folders, err := x.pairs(`SELECT short, state FROM folders_names`)
	if err != nil {
		return nil, err
	}
	records, err := x.c.Files("extensions/*/record.json")
	if err != nil {
		return nil, err
	}
	return func(name string) string {
		if strings.ContainsAny(name, "/:") {
			return name
		}
		if address, is := addresses[name]; is {
			return withoutHost(address)
		}
		if _, is := folders[name]; !is && slices.ContainsFunc(records, func(p string) bool { return path.Base(path.Dir(p)) == name }) {
			return "extension:" + name
		}
		if shortName().MatchString(name) {
			return name
		}
		return ""
	}, nil
}

func (x *run) pairs(query string) (map[string]string, error) {
	rows, err := x.tx.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// ownLists are the lists of the sessions that still run or can be taken up again; those
// of any other are dropped.
func (x *run) ownLists() ([]settings.OwnList, error) {
	var there int
	if err := x.tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, OwnTable).Scan(&there); err != nil || there == 0 {
		return nil, err
	}
	rows, err := x.tx.Query(`SELECT s.id, s.folder, s.address, o.item FROM ` + OwnTable + ` o JOIN sessions s ON s.id = o.session
		WHERE s.state = 'active' AND s.address != '' AND s.folder != '' ORDER BY s.created, s.id, o.pos`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []settings.OwnList
	last := sql.NullString{}
	for rows.Next() {
		var id, folder, address, text string
		if err := rows.Scan(&id, &folder, &address, &text); err != nil {
			return nil, err
		}
		if !last.Valid || last.String != id {
			last = sql.NullString{String: id, Valid: true}
			out = append(out, settings.OwnList{Folder: folder, Session: withoutHost(address)})
		}
		var item any
		if json.Unmarshal([]byte(text), &item) == nil {
			out[len(out)-1].Items = append(out[len(out)-1].Items, item)
		}
	}
	return out, rows.Err()
}

func withoutHost(address string) string {
	_, rest, ok := strings.Cut(address, "/")
	if !ok {
		return ""
	}
	return rest
}
