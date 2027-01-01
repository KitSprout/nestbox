package listing

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/manifest"
)

// State is ok, or problem with the first reason that holds, by how much each holds up:
// everything the extension does; what goes through its background service; nothing, as
// what its health check says, an item or a report that it did not take and a run that
// looked for messages; and a command
// of which the program is missing or that is turned off, that command.
func State(x *extform.Installed, h manifest.Host) (state, reason string) {
	if why := x.Unusable(); why != "" {
		return "problem", why
	}
	r := manifest.CheckPrepared(x.Dir, h, x.Record.Environment)
	why := slices.Clone(r.Problems[:len(r.Problems)-r.Missing])
	why = append(why, keepsEnding(x), mute(x), unwell(x))
	if x.Failure != "" {
		why = append(why, "a message could not be handed to it: "+x.Failure)
	}
	why = append(append(append(why, x.NotTaken(), x.NotFetched()), r.Problems[len(r.Problems)-r.Missing:]...), r.Warnings...)
	for _, s := range why {
		if s != "" {
			return "problem", s
		}
	}
	return "ok", ""
}

// docs is where the extension's documentation is: an address, or the full
// path of a file in its folder; "" when it names none.
func docs(x *extform.Installed) string {
	switch {
	case x.Manifest == nil:
		return ""
	case strings.HasPrefix(x.Manifest.Docs, "./"):
		return filepath.Join(x.Dir, x.Manifest.Docs)
	}
	return x.Manifest.Docs
}

// channel says whether the background service has a channel, on which it says how the
// extension stands and where its page is.
func channel(x *extform.Installed) bool {
	return x.Manifest != nil && x.Manifest.Service != nil && x.Manifest.Service.Channel != ""
}

// CountsOf is what of says still counts, run being the process of the background
// service, 0 where none runs, and began when that did.
func CountsOf(x *extform.Installed, says extform.Says, run int, began time.Time) extform.Says {
	if channel(x) != (says.Run != 0) || says.Run != 0 && (says.Run != run || !says.Began.Equal(began)) || says.Run == 0 && says.Revision != x.Revision {
		return extform.Says{}
	}
	return says
}

// unwell is why it does not work by its own word; "" when it says so nowhere.
func unwell(x *extform.Installed) string {
	h := x.Stand.Health.Last
	switch {
	case h == nil || h.State != extform.HealthProblem:
		return ""
	case h.Message == "":
		return "it says that it does not work"
	}
	return h.Message
}

// mute says that its background service writes on its channel without a pause, or does not
// answer there; "" when neither holds, or it has none.
func mute(x *extform.Installed) string {
	switch {
	case !channel(x):
		return ""
	case x.Stand.Service.Loud:
		return "its background service writes on its channel without a pause and is held back"
	case !x.Stand.Service.Mute:
		return ""
	}
	return "its background service does not answer on its channel"
}

// listedHealth is nil when it has nothing to say how it stands with, or said nothing yet.
func listedHealth(x *extform.Installed) *extform.ListedHealth {
	n := x.Stand.Health
	switch {
	case x.Manifest.Health == nil && !channel(x):
	case n.Last != nil:
		return &extform.ListedHealth{State: n.Last.State, Message: n.Last.Message, At: &n.Last.At}
	case n.Checking:
		return &extform.ListedHealth{State: extform.HealthChecking}
	}
	return nil
}

func listedPage(x *extform.Installed) *extform.ListedPage {
	if x.Manifest.Page == nil {
		return nil
	}
	return &extform.ListedPage{URL: PageURL(x)}
}

var settingIn = regexp.MustCompile(`\{settings\.([^{}]*)\}`)

// PageURL is the address of its page: that of its manifest with the settings filled in,
// or what its service said; "" while there is none.
func PageURL(x *extform.Installed) string {
	if x.Manifest == nil || x.Manifest.Page == nil {
		return ""
	}
	form := x.Manifest.Page.URL
	if form == "" {
		return x.Stand.Page
	}
	whole := true
	filled := settingIn.ReplaceAllStringFunc(form, func(in string) string {
		s, ok := x.Manifest.Setting(settingIn.FindStringSubmatch(in)[1])
		v, has := x.Value(s)
		whole = whole && ok && has && !s.Secret
		return v
	})
	if _, err := manifest.PageAddress(filled); err != nil || !whole {
		return ""
	}
	return filled
}

// ServiceEnds is how many ends in a row, with no run that reached the
// keeper's stable time, make the extension's state problem.
//
//nestbox:fixed ext_service_ends
const ServiceEnds = 3

// KeepsEnding says whether the extension's background service is a problem: it ended
// ServiceEnds times in a row before the keeper's stable time.
func KeepsEnding(x *extform.Installed) bool {
	return x.Manifest != nil && x.Manifest.Service != nil && !x.Record.ServiceOff && !x.ServiceHeld() &&
		x.Stand.Service.Ends >= ServiceEnds && x.Stand.Service.LastEnd != nil
}

// keepsEnding says so with its last line; "" when it does not.
func keepsEnding(x *extform.Installed) string {
	if !KeepsEnding(x) {
		return ""
	}
	n, last := x.Stand.Service, ""
	if k := len(n.Lines); k > 0 {
		last = n.Lines[k-1]
	}
	switch {
	case n.LastEnd.Refused(): // it printed nothing; the lines are of a run before
		last = "its program could not be started"
	case last != "":
	case n.LastEnd.ExitCode != nil:
		last = fmt.Sprintf("exit code %d", *n.LastEnd.ExitCode)
	default:
		last = "ended by a signal"
	}
	return "its background service keeps ending: " + last
}

// listedService is nil when the extension has no background service.
func listedService(x *extform.Installed) *extform.ListedService {
	if x.Manifest == nil || x.Manifest.Service == nil {
		return nil
	}
	n := x.Stand.Service
	l := &extform.ListedService{State: n.State, Reason: n.Reason, LastEnd: n.LastEnd, NotRead: []string{}}
	switch { // what the user chose counts, also before its hold is there or gone
	case x.Record.ServiceOff:
		l.State, l.Reason = ipc.HoldOff, ""
	case x.ServiceHeld():
		l.State, l.Reason = ipc.StateHeld, extform.HoldNotAllowed
	case n.State == "", n.State == ipc.HoldOff:
		l.State = ipc.StateStarting
	}
	if l.State == n.State && !n.Since.IsZero() {
		l.Since = &n.Since
	}
	return l
}
