package tables

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// Until form 2 of the database each extension had files of its own beside its folders:
// its record, and what the warden noted of it.
const (
	recordFiles  = "extensions/*/record.json"
	failureFiles = "extensions/*/failure.json"
	reportFiles  = "extensions/*/report.json"
	// formerForm is the highest form of such a record.
	formerForm = 1
)

// former is a record as those versions wrote it.
type former struct {
	V                   int                      `json:"v"`
	Source              extform.Source           `json:"source"`
	Version             string                   `json:"version"`
	Previous            string                   `json:"previous"`
	Environment         string                   `json:"environment"`
	PreviousEnvironment string                   `json:"previous_environment"`
	Settings            map[string]string        `json:"settings"`
	Allowed             map[string]formerAllowed `json:"allowed"`
	Messages            *struct {
		Credential string          `json:"credential"`
		Folders    []string        `json:"folders"`
		Handling   string          `json:"handling"`
		Task       string          `json:"task"`
		From       formerAllowed   `json:"from"`
		Subscribe  []manifest.Take `json:"subscribe"`
	} `json:"messages"`
	Report *struct {
		On    bool          `json:"on"`
		Live  bool          `json:"live"`
		Every time.Duration `json:"every"`
	} `json:"report"`
	Added time.Time `json:"added"`
}

// formerAllowed had a tick for sessions opened by hand; they count as their folder now.
type formerAllowed struct {
	All     bool     `json:"all"`
	Folders []string `json:"folders"`
	ByHand  bool     `json:"by_hand"`
}

func (a formerAllowed) now() extform.Allowed {
	return extform.Allowed{All: a.All, Folders: a.Folders}
}

// convertRecords makes a row of each record. The files go once the rows are written for
// good; one that cannot be read stays, and its extension has a row that says so.
var convertRecords = decl.Converter{Format: store.FormatName, From: 1, Converts: []string{recordFiles, failureFiles, reportFiles},
	Run: func(c decl.Conversion) error {
		files, err := c.Files(recordFiles)
		if err != nil {
			return err
		}
		c.Count(recordFiles, len(files))
		for _, f := range files {
			name := path.Base(path.Dir(f))
			if manifest.CheckName(name) != nil {
				continue // it was never one
			}
			r, err := rowOf(c, f, name)
			if err != nil {
				return fmt.Errorf("%s: %w", f, err)
			}
			query, args := saved(name, r)
			if _, err := c.Tx().Exec(query, args...); err != nil {
				return fmt.Errorf("%s: %w", f, err)
			}
		}
		return nil
	},
	Drops: func(c decl.Conversion) ([]string, error) {
		// Only the files of an extension whose row has what they hold.
		q, err := c.Tx().Query(`SELECT name FROM extensions_installed WHERE unread = ''`)
		if err != nil {
			return nil, err
		}
		defer q.Close()
		has := map[string]bool{}
		for q.Next() {
			var name string
			if err := q.Scan(&name); err != nil {
				return nil, err
			}
			has[name] = true
		}
		var out []string
		for _, pattern := range []string{recordFiles, failureFiles, reportFiles} {
			files, err := c.Files(pattern)
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				if has[path.Base(path.Dir(f))] {
					out = append(out, f)
				}
			}
		}
		return out, q.Err()
	}}

func readFormer(c decl.Conversion, file string) (r former, text []byte, err error) {
	b, ok, err := c.Read(file)
	switch {
	case err != nil:
		return r, nil, err
	case !ok:
		return r, nil, fmt.Errorf("it is gone")
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, b, err
	}
	if r.V > formerForm {
		return r, b, fmt.Errorf("it is of form %d", r.V)
	}
	return r, b, nil
}

// rowOf is the row that the record in file becomes.
func rowOf(c decl.Conversion, file, name string) (extform.Row, error) {
	out := extform.Row{Revision: 1}
	r, _, err := readFormer(c, file)
	if err != nil {
		out.Unread = fmt.Sprintf("its record %s cannot be read", c.Place(file))
		c.Changed(recordFiles, name, fmt.Sprintf("The record of the extension %s cannot be read, so what was chosen for it is not known; the file stays: %s.", name, c.Place(file)), true)
		return out, nil
	}
	out.Record = extform.Record{Source: r.Source, Version: r.Version, Previous: r.Previous, Environment: r.Environment,
		PreviousEnvironment: r.PreviousEnvironment, Settings: r.Settings, Allowed: map[string]extform.Allowed{}, Added: r.Added}
	for _, action := range slices.Sorted(maps.Keys(r.Allowed)) {
		a := r.Allowed[action]
		out.Allowed[action] = a.now()
		if a.ByHand {
			byHandGoes(c, name, fmt.Sprintf("The action %q of the extension %s", action, name), "allowed", a)
		}
	}
	if p := r.Report; p != nil {
		out.Report = &manifest.ReportChoice{On: p.On, Live: p.Live, Every: p.Every}
	}
	if b, ok, err := c.Read(path.Join(path.Dir(file), "failure.json")); err != nil {
		return out, err
	} else if ok {
		var f struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(b, &f)
		out.Failure = f.Reason
	}
	var takes []manifest.Take
	if m := r.Messages; m != nil {
		out.Messages = &extform.Sending{Credential: m.Credential, Folders: m.Folders, Handling: m.Handling, Task: m.Task, From: m.From.now()}
		takes = m.Subscribe
	}
	out.Manifest = manifestOf(c, file, r, takes)
	out.Unsettled, err = disk.LeftOf(layout.Layout{Data: c.Place("")}, name)
	return out, err
}

// byHandGoes names in the record what, which was so for sessions opened by hand by a tick of
// its own. It is told where nothing else is left.
func byHandGoes(c decl.Conversion, name, what, is string, a formerAllowed) {
	where, tell := "in the sessions of "+manifest.AndList(a.Folders), false
	switch {
	case a.All:
		where = "in every session"
	case len(a.Folders) == 0:
		where, tell = "nowhere", true
	}
	text := fmt.Sprintf("%s was also %s in sessions you open by hand, which count as sessions of their folder now; it is %s %s.", what, is, is, where)
	if tell {
		text = fmt.Sprintf("%s was %s only in sessions you open by hand, which count as sessions of their folder now; it is %s nowhere until you choose with 'nestbox extensions set %s'.", what, is, is, name)
	}
	c.Changed(recordFiles, name, text, tell)
}

// manifestOf is the manifest as it was last taken up: that in the folder of the version
// in use, or the user's own, and where that cannot be read, or takes something else than
// what the user agreed to, what the record has of it.
func manifestOf(c decl.Conversion, file string, r former, takes []manifest.Take) string {
	dir := r.Source.Address
	if r.Source.Kind != extform.FromFolder {
		dir = filepath.Join(c.Place(path.Dir(file)), "versions", r.Version)
	}
	b, err := os.ReadFile(filepath.Join(dir, manifest.File))
	if err == nil {
		now, _, number := manifest.TakenUp(string(b))
		agreed, _, _ := manifest.TakenUp(manifest.FormerText(takes))
		if r.Messages == nil || number == 1 && reflect.DeepEqual(now, agreed) {
			return string(b)
		}
	}
	if r.Messages == nil {
		return ""
	}
	return manifest.FormerText(takes)
}
