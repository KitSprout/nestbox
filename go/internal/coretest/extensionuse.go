package coretest

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/listing"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
)

// What the module extensions does with an extension, for the tests of the packages that may
// not import it.

// RunCaller is who asks for a run.
type RunCaller = programs.RunCaller

// EndsOfAProblem is how many ends of a service in a row make a problem.
const EndsOfAProblem = listing.ServiceEnds

// OrderRun is the run of x that a asks for, as the warden answers it.
func OrderRun(lay layout.Layout, x *extform.Installed, a extrun.RunArgs, who RunCaller, h manifest.Host, now time.Time) (extrun.RunReply, *api.Error) {
	return programs.Order(lay, x, a, who, h, now, nil)
}

// RunGone is the refusal of a command that is not there any more.
func RunGone(name, command string) *api.Error { return programs.Gone(name, command) }

// RunChanging is the refusal of a run while the extension is being changed.
func RunChanging(who RunCaller, name string) *api.Error { return programs.Changing(who, name) }

// ListExtensions is the listing of the extensions of list.
func ListExtensions(list []*extform.Installed, h manifest.Host) extform.Listing {
	return listing.ListAll(list, h)
}

// IssueCredential gives the extension name a new credential and returns the form that its
// record keeps.
func IssueCredential(lay layout.Layout, name string) (string, error) {
	return disk.IssueCredential(lay, name)
}

// HandTo hands h over to the extension that SaveExtension installed.
func HandTo(ctx context.Context, lay layout.Layout, h extform.Handing, version string, clk clock.Clock, environ []string) extform.Outcome {
	return programs.Hand(ctx, lay, h, func(name string) (extform.Row, bool) { return ExtensionRow(lay, name) }, version, clk, environ)
}

// SendAs has the program of the extension name send a message by a request of its own, the
// extension read anew; the error is that of the answer.
func (h *Harness) SendAs(c core.Core, name string, b envelope.Send) error {
	x := core.Extensions(c).(interface {
		installed.Extensions
		Messages() installed.Messages
	})
	var a envelope.Answer
	x.Fresh(name, func() {
		a, _ = x.Messages().Answer(&extform.Installed{Name: name}, envelope.Envelope{Type: envelope.TypeSend.Name, ID: fmt.Sprint("r-", c.Now().UnixNano(), "-", asked.Add(1)), Body: &b})
	})
	h.Settle()
	if a.Error != nil {
		return a.Error
	}
	return nil
}

var asked atomic.Int64
