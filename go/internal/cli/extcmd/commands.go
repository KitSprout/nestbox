// Package extcmd is the commands of extensions: those that list, add, set,
// update, remove and check them, and the running of a command an installed
// extension brings.
package extcmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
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

// Find opens an installed extension and adds its commands to the table,
// so that they are found, parsed and explained like nestbox's own; nil when
// no extension has the name.
func Find(r *console.Run, name string) *extension.Installed {
	x, err := extension.Open(r.Env.Layout, host(r), name)
	if err != nil {
		return nil
	}
	add(r, x)
	return x
}

func add(r *console.Run, x *extension.Installed) {
	if x.Manifest == nil {
		return
	}
	r.Table.About[x.Name] = x.Manifest.Brief
	for _, c := range x.Manifest.Commands {
		if c.Name != "" {
			r.Table.Cmds = append(r.Table.Cmds, commandOf(x, c))
		}
	}
}

// All opens every installed extension, for the help.
func All(r *console.Run) []*extension.Installed {
	list := extension.List(r.Env.Layout, host(r))
	for _, x := range list {
		add(r, x)
	}
	return list
}

// commandOf is an extension's command as the command line handles a
// declared one. It is made while nestbox runs, so it is no declaration of the
// program and stands in no document.
func commandOf(x *extension.Installed, c manifest.Command) console.Command {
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
func Problem(r *console.Run, x *extension.Installed) int {
	msg := fmt.Sprintf("%s cannot be used: %s", x.Name, x.Problem)
	if x.Fix != "" {
		msg += "; " + x.Fix
	}
	return r.PrintError(unusable("%s", msg))
}
