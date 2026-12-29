// Package refusal is what the warden answers a request that it does not carry out:
// from the wrong caller, or while its database is of another form. It holds the
// words alone; who is refused, the core decides.
package refusal

import (
	"encoding/json"
	"fmt"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// Text is what a command refused outside a terminal of the user's own
// answers: that it can be run there, and which tool does the same in a
// session.
func Text(decls []*decl.Decl, op decl.Op) string {
	name := op.Name
	if alias, ok := commandOpOf[name]; ok {
		name = alias
	}
	text := "N" + decl.NotOwnTerminal[1:] + "; run it in your own terminal on the host"
	for _, d := range decls {
		for _, t := range d.Tools() {
			switch {
			case t.Op == name && (t.EntryOnly || op.Kind == decl.Change):
				return text + ". In an entry session the tool " + t.Name + " does it."
			case t.Op == name:
				return text + ". In a session nestbox started the tool " + t.Name + " does it."
			case t.Proposes && slices.ContainsFunc(decl.ProposedKinds(decls), func(k decl.ChangeKind) bool { return k.Name == name }):
				return text + ", or ask in an entry session, where the tool " + t.Name + " does it."
			}
		}
	}
	return text + "."
}

// commandOpOf names, for an operation a command calls before its own, the
// command's operation: the confirm command first asks for the change's
// display and its code.
var commandOpOf = map[string]string{coredecl.OpDisplay: coredecl.OpConfirm}

// Subject names a refused change in words: the command or tool a person knows it
// by. asked is the operation that was called, by the tool, "" for none, with args.
func Subject(decls []*decl.Decl, op decl.Op, asked, tool string, args json.RawMessage) string {
	name := op.Name
	if alias, ok := commandOpOf[name]; ok {
		name = alias
	}
	if tool != "" {
		return "The tool " + tool
	}
	for _, d := range decls {
		for _, c := range d.Commands() {
			if c.Asks(name) && (asked != name || c.Makes(name, args)) {
				return "nestbox " + c.Name
			}
		}
	}
	return "A change request"
}

// OfChangeTool reports whether name is a tool that asks for a change.
func OfChangeTool(name string) bool {
	return name == coredecl.ToolPropose || name == coredecl.ToolConfirm || name == coredecl.ToolReject
}

// CodeNewer is the code of the answer to every request while the database is
// for a newer reader; store.OlderError has that of data of an earlier form.
const CodeNewer = "database_newer"

// Newer is the answer of every request while the database is for a
// newer reader: the versions and the ways out, the one back to a saved copy of the
// data among them where one is kept.
func Newer(n *store.NewerError, version, db string, kept bool) *api.Error {
	by := n.WrittenBy
	if !releases.ValidVersion(by) {
		by = ""
	}
	return &api.Error{Code: CodeNewer, Exit: api.ExitError,
		Message: fmt.Sprintf("The database was written by nestbox %s for readers of version %d or newer; this "+
			"nestbox %s reads version %d, so it manages nothing.", n.WrittenBy, n.MinReader, version, n.Reader),
		Where: switchlog.WaysOut(by, version, db, kept)}
}

// Older is the answer of every request while the stored data is of an
// earlier form: who wrote it, which version runs and what to do. Nothing is
// converted at a start; data that no release converts stays as it is.
func Older(o *store.OlderError, version string) *api.Error {
	e := &api.Error{Code: o.Code(), Exit: api.ExitError,
		Message: fmt.Sprintf("The database was written by nestbox %s in form %d; this nestbox %s uses form %d, so it manages nothing.",
			o.WrittenBy, o.Form, version, o.Reader), Where: "Run 'nestbox install' to convert it."}
	if o.Copies != "" {
		e.Message = fmt.Sprintf("The database is missing or damaged, and its copies in %s cannot be read, so this nestbox %s "+
			"manages nothing and begins nothing anew.", o.Copies, version)
		e.Where = "To go on, " + o.AllowCopies() + "; nestbox then goes on by itself within a minute."
	} else if o.Form < 1 {
		e.Message = fmt.Sprintf("The data location was written by nestbox %s, which used other names; no release converts this data, so this "+
			"nestbox %s manages nothing and leaves it as it is.", o.WrittenBy, version)
		e.Where = fmt.Sprintf("To begin anew, move %s away and run 'nestbox install'.", o.Data)
	}
	return e
}
