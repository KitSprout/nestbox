package coretest

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/extensions"
	"nestbox/internal/layout"
)

// ExtensionChanges is a warden with the module of the extensions over the data location
// of a test of the command line, so that the changes that a command asks for are made
// as they are made in use.
type ExtensionChanges struct {
	*Harness
	c core.Core
}

func (*ExtensionChanges) Name() string       { return "extension_changes" }
func (*ExtensionChanges) Declare(*decl.Decl) {}
func (x *ExtensionChanges) Start(c core.Core) error {
	x.c = c
	return nil
}

// NewExtensionChanges starts one that lists the folders.
func NewExtensionChanges(t testing.TB, lay layout.Layout, version string, folders ...string) *ExtensionChanges {
	t.Helper()
	x := &ExtensionChanges{}
	x.Harness = New(t, Options{At: &lay, Folders: folders, Version: version}, extensions.New(), x)
	return x
}

// Knows says whether the change of a request about one is a change of this warden's.
func (x *ExtensionChanges) Knows(req api.Request) bool {
	var a struct{ ID string }
	_ = json.Unmarshal(req.Args, &a)
	return strings.HasPrefix(a.ID, "chg-") && x.Call(Terminal(), true, coredecl.OpStatus, a).OK
}

// Answer answers a request of the user's at a terminal, by the rows as they are now.
func (x *ExtensionChanges) Answer(req api.Request) api.Response {
	x.T.Helper()
	core.Extensions(x.c).Changed("")
	x.Settle()
	return x.Call(Terminal(), true, req.Op, req.Args)
}

// OfExtension says whether an operation changes an extension.
func OfExtension(op string) bool {
	switch op {
	case extension.KindAdd, extension.KindUpdate, extension.KindSet, extension.KindRemove, extension.OpLook, extension.OpLookEnd, extension.OpSecrets:
		return true
	}
	return false
}
