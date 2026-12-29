package extensions

import (
	"context"
	"slices"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/logx"
)

// codeNameClash tells of an extension that has the name of a command of the nestbox in
// use.
var codeNameClash = events.Define("extension_name_clash", events.Action, events.Brief("nestbox has a command named {extension}"),
	events.Says("", "nestbox has a command of its own named {extension}, which an installed extension is named, so nothing of that extension runs.",
		"For each, run 'nestbox extensions remove <name>', then add it again with --as <another name>."),
	events.Doc("The nestbox in use has a top-level word that an installed extension is named, as after an update that the user asked for: nestbox's own command has the word, and the extension rests with its settings and its data. It closes once no installed extension has such a name."))

// names tells of the extensions whose names nestbox's own commands have.
type names struct {
	c    core.Core
	book *book
	told string
}

func newNames(c core.Core, b *book) {
	n := &names{c: c, book: b}
	c.At(c.Now(), core.Act, "extensions.names", func() {
		n.former()
		n.told = "?" // what a warden before told stays open, or is closed
		n.look()
	})
	c.On(core.OnNotify(installed.NotifyChanged, core.Observe, func(any) { n.look() }))
}

// former closes an event that an earlier version of nestbox left open, which told by it
// of a version that waited: what rests now is told anew.
func (n *names) former() {
	open, err := n.c.Events().Open(context.Background())
	if err != nil {
		n.c.Log().WarnErr("extensions.names", logx.Code(err, "db_read"), "the open events could not be read")
		return
	}
	for _, e := range open {
		if e.Code == codeNameClash.Name() && e.Fields["version"] != "" {
			n.c.Resolve(codeNameClash, "", e.Key)
		}
	}
}

func (n *names) look() {
	var taken []string
	for name := range *n.book.rows.Load() {
		taken = append(taken, name)
	}
	taken = extension.Clashes(taken, n.book.words)
	slices.Sort(taken)
	text := strings.Join(taken, ", ")
	if text == n.told {
		return
	}
	n.told = text
	if text == "" {
		n.c.Resolve(codeNameClash, "", n.c.Host())
		return
	}
	n.c.Log().Warn("extensions.names", codeNameClash.Name(), "nestbox has a command named as an installed extension, which rests", "extension", text)
	n.c.Emit(codeNameClash, events.Occurrence{Key: n.c.Host(), Fields: map[string]string{"extension": text}})
}
