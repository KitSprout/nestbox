package changes

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
)

// planRemove says what goes with an extension and what is kept.
func (m *Module) planRemove(r change.PlanRequest) (change.Plan, error) {
	var c extform.RemoveContent
	if err := json.Unmarshal(r.Content, &c); err != nil || c.Extension == "" {
		return change.Plan{}, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "The removal of an extension needs extension, its installed name."}
	}
	x, now, err := m.installed(c.Extension, c.From)
	if err != nil {
		return change.Plan{}, err
	}
	lay := m.c.Layout()
	d := details{From: now.Revision, Source: now.Source.Shown()}
	if disk.Data(lay, x.Name) {
		if d.Data = disk.DataAt(lay, x.Name, m.home); now.Moving != "" { // where it is once the move is settled
			d.Data = m.home(lay.ExtensionData(x.Name))
		}
	}
	goes := []string{"its commands", "its settings", "what Claude may run"}
	if disk.Secrets(lay, x.Name) {
		goes = append(goes, "its secrets")
	}
	if _, err := os.Stat(lay.ExtensionDataPrev(x.Name)); err == nil {
		goes = append(goes, "the copy of its data from before its last update")
	}
	sentence := "Remove " + x.Name
	if d.Data != "" {
		sentence += " and keep its data in " + d.Data
	}
	if len(goes) > 3 {
		sentence += "; " + strings.Join(goes[3:], " and ") + map[bool]string{true: " is", false: " are"}[len(goes) == 4 && goes[3] != "its secrets"] + " deleted"
	}
	sentence += "."
	lines := []string{"Deleted: " + strings.Join(goes, ", ")}
	if x.Manifest != nil && x.Manifest.Service != nil {
		lines = append(lines, "Stopped: its background service")
	}
	if now.Messages != nil {
		lines = append(lines, "Messages: messages and replies not handed to it yet end as failed, and what else waits for it is deleted; what it sent stays in the inbox, and the items of the delivery lists that name it are taken out")
	}
	if now.Source.Kind == extform.FromFolder {
		lines = append(lines, "Not touched: the folder it runs in, "+m.home(now.Source.Address))
	}
	return change.Plan{Target: "extension " + x.Name, What: "remove " + x.Name, Sentence: sentence, Lines: append(lines, "Applies at once."),
		Targets: target(x.Name), Content: c, NeedsConfirm: true, Details: d}, nil
}

// applyRemove stops the service, takes the row away, by which all of the extension is
// gone for everybody, and then its files. Cut off, it goes on where it was.
func (m *Module) applyRemove(a *change.Applying) {
	var c extform.RemoveContent
	_ = json.Unmarshal([]byte(a.Change.Content), &c)
	d, name := detailsOf(a.Change), c.Extension
	_, now, there := m.book.Now(name)
	switch {
	case !there && a.Progress() != "": // its row is gone
		m.takeAway(a, name, d)
		return
	case there && a.Progress() == stepRemove: // it was added again since
		a.Done()
		return
	case !there || now.Revision != d.From:
		a.Refuse(meanwhile(name))
		if there {
			m.book.Changed(name) // its service starts again
		}
		return
	}
	a.Step(stepStop)
	m.book.StopService(name, func(err error) {
		if err != nil { // what goes on is ended with the row, whose service the keeper then drops
			m.c.Log().WarnErr("extensions.remove", err, "the background service of an extension that is removed did not end at once", "extension", name)
		}
		m.takeAway(a, name, d)
	})
}

// removalEnded has the service of an extension run again whose removal was given up.
func (m *Module) removalEnded(r confirm.Record) {
	var c extform.RemoveContent
	_ = json.Unmarshal([]byte(r.Content), &c)
	if _, _, there := m.book.Now(c.Extension); there && r.Progress != "" {
		m.book.Changed(c.Extension)
	}
}

func (m *Module) takeAway(a *change.Applying, name string, d details) {
	// By the note of a move alone it is known which folder holds its data.
	m.settle(name, func(err error) {
		if err != nil {
			a.Fail(err)
			return
		}
		m.dropRow(a, name, d)
	})
}

// dropRow takes the row away, and then the files.
func (m *Module) dropRow(a *change.Applying, name string, d details) {
	m.free(a, func() {
		_, now, there := m.book.Now(name)
		if there && now.Revision != d.From {
			a.Refuse(meanwhile(name))
			m.book.Changed(name) // its service starts again
			return
		}
		if there {
			err := m.book.Write(name, nil, "")
			m.book.Changed(name)
			if err != nil {
				a.Fail(err)
				return
			}
		}
		a.Step(stepRemove) // told only once it is so
		m.files(func() error {
			return disk.Remove(m.c.Layout(), name)
		}, func(err error) {
			if err != nil {
				a.Fail(err)
				return
			}
			a.Done()
		})
	})
}

func (m *Module) removed(r confirm.Record) string {
	var c extform.RemoveContent
	_ = json.Unmarshal([]byte(r.Content), &c)
	if d := detailsOf(r); d.Data != "" {
		return fmt.Sprintf("%s was removed; its data is kept in %s.", c.Extension, d.Data)
	}
	return c.Extension + " was removed."
}

// removing says what a removal that is not through waits for.
func (m *Module) removing(r confirm.Record) string {
	var c extform.RemoveContent
	_ = json.Unmarshal([]byte(r.Content), &c)
	if r.Failures > 0 && r.Progress == stepRemove {
		return fmt.Sprintf("%s was removed, and some of its files in %s could not be deleted yet; nestbox tries again.", c.Extension, m.home(m.c.Layout().Extension(c.Extension)))
	}
	return ""
}

// addAgain is what to do instead of undoing a removal.
func (m *Module) addAgain(r confirm.Record) string {
	d := detailsOf(r)
	if d.Source == "" {
		return ""
	}
	return fmt.Sprintf("Run 'nestbox extensions add %s' to add it again; it takes up its data.", textOf(m.home(d.Source)))
}

// textOf is a source as one word of a command line.
func textOf(source string) string {
	if strings.ContainsAny(source, " '\"$&;()<>|*?[]\\") {
		return `"` + strings.NewReplacer(`"`, `\"`, `$`, `\$`, `\`, `\\`).Replace(source) + `"`
	}
	return source
}
