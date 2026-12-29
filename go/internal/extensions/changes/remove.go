package changes

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/extension"
)

// planRemove says what goes with an extension and what is kept.
func (m *Module) planRemove(r change.PlanRequest) (change.Plan, error) {
	var c extension.RemoveContent
	if err := json.Unmarshal(r.Content, &c); err != nil || c.Extension == "" {
		return change.Plan{}, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "The removal of an extension needs extension, its installed name."}
	}
	x, now, err := m.installed(c.Extension, c.From)
	if err != nil {
		return change.Plan{}, err
	}
	lay := m.c.Layout()
	d := details{From: now.Revision, Source: now.Source.Shown()}
	if extension.Data(lay, x.Name) {
		d.Data = extension.DataAt(lay, x.Name, m.home)
	}
	sentence := "Remove " + x.Name + "."
	if d.Data != "" {
		sentence = "Remove " + x.Name + " and keep its data in " + d.Data + "."
	}
	goes := []string{"its commands", "its settings", "what Claude may run"}
	if entries, _ := os.ReadDir(lay.ExtensionSecrets(x.Name)); len(entries) > 0 {
		goes = append(goes, "its secrets")
	}
	if _, err := os.Stat(lay.ExtensionDataPrev(x.Name)); err == nil {
		goes = append(goes, "the copy of its data from before its last update")
	}
	lines := []string{"Deleted: " + strings.Join(goes, ", ")}
	if x.Manifest != nil && x.Manifest.Service != nil {
		lines = append(lines, "Stopped: its background service")
	}
	if now.Messages != nil {
		lines = append(lines, "Messages: what was not handed to it yet ends as failed; what it sent stays in the inbox")
	}
	if now.Source.Kind == extension.FromFolder {
		lines = append(lines, "Not touched: the folder it runs in, "+m.home(now.Source.Address))
	}
	return change.Plan{Target: "extension " + x.Name, What: "remove " + x.Name, Sentence: sentence, Lines: append(lines, "Applies at once."),
		Targets: target(x.Name), Content: c, NeedsConfirm: true, Details: d}, nil
}

// applyRemove stops the service, takes the row away, by which all of the extension is
// gone for everybody, and then its files. Cut off, it goes on where it was.
func (m *Module) applyRemove(a *change.Applying) {
	var c extension.RemoveContent
	_ = json.Unmarshal([]byte(a.Change.Content), &c)
	d, name := detailsOf(a.Change), c.Extension
	if a.Progress() == stepRemove {
		m.takeAway(a, name, d)
		return
	}
	if err := m.stands(name, d); err != nil {
		a.Refuse(err)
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

func (m *Module) takeAway(a *change.Applying, name string, d details) {
	m.free(a, name, func() {
		_, now, there := m.book.Now(name)
		if there && now.Revision != d.From {
			if a.Progress() == stepRemove { // it was added again since
				a.Done()
				return
			}
			a.Refuse(meanwhile(name))
			m.book.Changed(name) // its service starts again
			return
		}
		a.Step(stepRemove)
		if there {
			err := m.book.Write(name, nil, "")
			m.book.Changed(name)
			if err != nil {
				a.Fail(err)
				return
			}
		}
		m.files(name, func() error {
			if m.book.Installed(name) { // added again since
				return nil
			}
			return extension.Remove(m.c.Layout(), name)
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
	var c extension.RemoveContent
	_ = json.Unmarshal([]byte(r.Content), &c)
	if d := detailsOf(r); d.Data != "" {
		return fmt.Sprintf("%s was removed; its data is kept in %s.", c.Extension, d.Data)
	}
	return c.Extension + " was removed."
}

// removing says what a removal that is not through waits for.
func (m *Module) removing(r confirm.Record) string {
	var c extension.RemoveContent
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
