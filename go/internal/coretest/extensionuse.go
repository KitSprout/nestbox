package coretest

import (
	"context"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// What the module extensions does with an extension, for the tests of the packages that may
// not import it.

// RunCaller is who asks for a run.
type RunCaller = extension.RunCaller

// EndsOfAProblem is how many ends of a service in a row make a problem.
const EndsOfAProblem = extension.ServiceEnds

// OrderRun is the run of x that a asks for, as the warden answers it.
func OrderRun(lay layout.Layout, x *extension.Installed, a extension.RunArgs, who RunCaller, h manifest.Host, now time.Time) (extension.RunReply, *api.Error) {
	return extension.Order(lay, x, a, who, h, now, nil)
}

// RunGone is the refusal of a command that is not there any more.
func RunGone(name, command string) *api.Error { return extension.Gone(name, command) }

// RunChanging is the refusal of a run while the extension is being changed.
func RunChanging(who RunCaller, name string) *api.Error { return extension.Changing(who, name) }

// ListExtensions is the listing of the extensions of list.
func ListExtensions(list []*extension.Installed, h manifest.Host) extension.Listing {
	return extension.ListAll(list, h)
}

// IssueCredential gives the extension name a new credential and returns the form that its
// record keeps.
func IssueCredential(lay layout.Layout, name string) (string, error) {
	return extension.IssueCredential(lay, name)
}

// HandTo hands h over to the extension that SaveExtension installed.
func HandTo(ctx context.Context, lay layout.Layout, h extension.Handing, version string, clk clock.Clock, environ []string) extension.Outcome {
	return extension.Hand(ctx, lay, h, func(name string) (extension.Row, bool) { return ExtensionRow(lay, name) }, version, clk, environ)
}
