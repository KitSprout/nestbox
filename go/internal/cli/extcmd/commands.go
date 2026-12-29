// Package extcmd is the commands of extensions: those that list, add, set,
// update, remove and check them, and the running of a command an installed
// extension brings.
package extcmd

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// codeExtension is the reason code of an extension's command that failed.
const codeExtension = "extension_failed"

// failure is the error of an extension's command that failed. Where the reason
// among a is a switch of versions under way, it is the error every command gives
// then.
func failure(format string, a ...any) *api.Error {
	for _, x := range a {
		var u *extension.UpdatingError
		if err, ok := x.(error); ok && errors.As(err, &u) {
			return console.Updating(u.Journal)
		}
	}
	return &api.Error{Code: codeExtension, Exit: api.ExitError, Message: fmt.Sprintf(format, a...)}
}

// unusable is the error of an extension that cannot be installed or run.
func unusable(format string, a ...any) *api.Error {
	return &api.Error{Code: "extension_unusable", Exit: api.ExitError, Message: fmt.Sprintf(format, a...)}
}

// host is the host as an extension is checked against it.
func host(r *console.Run) manifest.Host { return manifest.ThisHost(r.Env.Version) }

// checkHost is the host as an extension is checked against it before it is
// added or updated, with the largest message the host takes.
func checkHost(r *console.Run) manifest.Host {
	h := host(r)
	h.MaxBodyKB = maxBodyKB(r)
	return h
}

// maxBodyKB reads messaging.max_body_kb from the host's settings: its default
// when it is not set or cannot be read, 0 when it is off.
func maxBodyKB(r *console.Run) int {
	var set struct {
		Messaging struct {
			MaxBodyKB any `toml:"max_body_kb"`
		} `toml:"messaging"`
	}
	if _, err := toml.DecodeFile(r.Env.Layout.HostSettings(), &set); err != nil {
		return manifest.DefaultMaxBodyKB
	}
	switch v := set.Messaging.MaxBodyKB.(type) {
	case int64:
		return int(v)
	case string:
		if v == "off" {
			return 0
		}
	}
	return manifest.DefaultMaxBodyKB
}

// find asks the warden for the installed extensions, the one of the name or every one
// for "".
func find(r *console.Run, name string) ([]extension.Listed, *api.Error) {
	var l extension.Listing
	e := ask(r, extension.OpList, extension.ListArgs{Extension: name}, &l)
	switch {
	case e == nil:
		return l.Rows, nil
	case e.Code == console.CodeNotInstalled: // without nestbox there is no extension
		return nil, nil
	}
	return nil, listRefused(e)
}

// listRefused is the error of a request for the list. A warden that does not know the
// operation is one of an earlier version.
func listRefused(e *api.Error) *api.Error {
	if e.Code != api.CodeUnknownOp {
		return e
	}
	return &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown,
		Message: "The nestbox warden that runs is of an earlier version, which cannot say what extensions there are.",
		Where:   "Try again once the update has ended; 'nestbox version' shows it."}
}

// Find asks the warden for an installed extension and adds its commands to the
// table, so that they are found, parsed and explained like nestbox's own; nil when
// no extension has the name. An error says why the warden could not be asked.
func Find(r *console.Run, name string) (*extension.Listed, *api.Error) {
	if manifest.CheckName(name) != nil {
		return nil, nil
	}
	rows, e := find(r, name)
	if e != nil || len(rows) == 0 {
		return nil, e
	}
	add(r, &rows[0])
	return &rows[0], nil
}

// Unknown is the error e of Find for a word that is no command of nestbox's own: an
// extension's or a slip of the hand, so it names the word before the reason.
func Unknown(word string, e *api.Error) *api.Error {
	told := *e
	told.Message = fmt.Sprintf("%q is no command of nestbox's own, and which extensions there are is not known: %s", word, textfmt.DiagnosticText(e.Message)) + "."
	return &told
}

func add(r *console.Run, x *extension.Listed) {
	if x.Version == "" {
		return
	}
	r.Table.About[x.Name] = x.Description
	for _, c := range x.Commands {
		if c.Name != "" {
			r.Table.Cmds = append(r.Table.Cmds, commandOf(x, c))
		}
	}
	if x.Page != nil {
		r.Table.Cmds = append(r.Table.Cmds, commandOf(x, opensPage))
	}
}

// helpWait is how long the help waits for the list of the extensions: what else it
// says does not need the warden.
const helpWait = 2 * time.Second

// All asks for every installed extension, for the help; known is false while the
// warden does not say.
func All(r *console.Run) (list []extension.Listed, known bool) {
	type answer struct {
		rows []extension.Listed
		e    *api.Error
	}
	got := make(chan answer, 1)
	go func() {
		rows, e := find(r, "")
		got <- answer{rows, e}
	}()
	late := r.Env.Clock.NewTimer(helpWait)
	defer late.Stop()
	select {
	case a := <-got:
		if a.e != nil {
			return nil, false
		}
		for i := range a.rows {
			add(r, &a.rows[i])
		}
		return a.rows, true
	case <-late.C():
		return nil, false
	}
}

// commandOf is an extension's command as the command line handles a
// declared one. It is made while nestbox runs, so it is no declaration of the
// program and stands in no document.
func commandOf(x *extension.Listed, c extension.ListedCommand) console.Command {
	var d decl.Command
	d.Name = x.Name + " " + c.Name
	d.Brief, d.Help, d.Group = c.Brief, c.Help, x.Name
	d.Kind = map[string]decl.CommandKind{manifest.Query: decl.CommandQuery, manifest.Action: decl.CommandAction,
		manifest.Change: decl.CommandChange}[c.Kind]
	d.NoFields = c.Output == nil
	docs := map[string]string{}
	form := []string{"nestbox", d.Name}
	for _, a := range c.Args {
		f := "<" + a.Name + ">"
		docs[f] = withChoices(a.Brief, a.Choices)
		if a.Many {
			f += "..."
		}
		if a.Optional {
			f = "[" + f + "]"
		}
		form = append(form, f)
	}
	for _, f := range c.Flags {
		o := decl.Flag{Name: f.Name, Doc: withChoices(f.Brief, f.Choices)}
		switch f.Type {
		case manifest.TypeSwitch:
		case manifest.TypeNumber:
			o.Value = "n"
		case manifest.TypePath:
			o.Value = "path"
		default:
			o.Value = f.Name
		}
		d.Flags = append(d.Flags, o)
		if o.Value == "" {
			form = append(form, "[--"+o.Name+"]")
		} else {
			form = append(form, "[--"+o.Name+" <"+o.Value+">]")
		}
	}
	d.Synopsis = strings.Join(form, " ")
	for _, e := range c.Examples {
		d.Examples = append(d.Examples, decl.Example{Line: "nestbox " + x.Name + " " + e})
	}
	if c.Output != nil {
		d.List = &decl.List{Rows: "rows", Empty: "No rows."}
		for i, col := range c.Output.Columns {
			d.List.Columns = append(d.List.Columns, decl.Column{Head: col.Head, Field: col.Field, Time: col.As == manifest.AsTime,
				Bytes: col.As == manifest.AsBytes, Seconds: col.As == manifest.AsSeconds, Text: i > 0 && col.As == manifest.AsText})
		}
	}
	return console.Command{Command: d, Words: strings.Fields(d.Name), Pos: console.Positionals(d), Ext: x, ExtCommand: c, ArgDocs: docs}
}

func withChoices(brief string, choices []string) string {
	if len(choices) == 0 {
		return brief
	}
	return brief + ": " + strings.Join(choices, ", ")
}

// Problem says why an extension's commands do not run.
func Problem(r *console.Run, x *extension.Listed) int { return cannotBeUsed(r, x.Name, x.Reason) }

func cannotBeUsed(r *console.Run, name, why string) int {
	return r.PrintError(unusable("%s cannot be used: %s", name, why))
}
