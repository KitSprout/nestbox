package extension

import (
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
)

// Says is what an extension last said of itself: by its health check, or on the channel
// of its background service.
type Says struct {
	Health *Health `json:"health,omitempty"`
	Page   string  `json:"page,omitempty"` // where its page is, said on the channel
	// Run is the process of the service that said it, 0 for the health check. What a run
	// said counts while that runs: the next one says it anew.
	Run int `json:"run,omitempty"`
	// Began is when that run began: another one can have the same process number.
	Began time.Time `json:"began,omitzero"`
	// Revision is that of the row for which the health check ran: what it said of the
	// extension as it was before a change does not count after it.
	Revision int64 `json:"revision,omitempty"`
}

// Health is how an extension said that it stands.
type Health struct {
	State   string    `json:"state"` // HealthOK or HealthProblem
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

// The states of Health; HealthChecking is shown while the first check runs.
const (
	HealthOK       = envelope.HealthOK
	HealthProblem  = envelope.HealthProblem
	HealthChecking = "checking"
)

// HealthNote is how an extension said that it stands, for whoever shows it.
type HealthNote struct {
	Last     *Health // nil while it said nothing
	Checking bool    // its check runs now
}

// channel says whether the background service has a channel, on which it says how the
// extension stands and where its page is.
func channel(x *Installed) bool {
	return x.Manifest != nil && x.Manifest.Service != nil && x.Manifest.Service.Channel != ""
}

// CountsOf is what of says still counts, run being the process of the background
// service, 0 where none runs, and began when that did.
func CountsOf(x *Installed, says Says, run int, began time.Time) Says {
	if channel(x) != (says.Run != 0) || says.Run != 0 && (says.Run != run || !says.Began.Equal(began)) || says.Run == 0 && says.Revision != x.Revision {
		return Says{}
	}
	return says
}

// unwell is why it does not work by its own word; "" when it says so nowhere.
func unwell(x *Installed) string {
	h := x.Stand.Health.Last
	switch {
	case h == nil || h.State != HealthProblem:
		return ""
	case h.Message == "":
		return "it says that it does not work"
	}
	return h.Message
}

// mute says that its background service writes on its channel without a pause, or does not
// answer there; "" when neither holds, or it has none.
func mute(x *Installed) string {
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
func listedHealth(x *Installed) *ListedHealth {
	n := x.Stand.Health
	switch {
	case x.Manifest.Health == nil && !channel(x):
	case n.Last != nil:
		return &ListedHealth{State: n.Last.State, Message: n.Last.Message, At: &n.Last.At}
	case n.Checking:
		return &ListedHealth{State: HealthChecking}
	}
	return nil
}

func listedPage(x *Installed) *ListedPage {
	if x.Manifest.Page == nil {
		return nil
	}
	return &ListedPage{URL: PageURL(x)}
}

var settingIn = regexp.MustCompile(`\{settings\.([^{}]*)\}`)

// PageURL is the address of its page: that of its manifest with the settings filled in,
// or what its service said; "" while there is none.
func PageURL(x *Installed) string {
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

// OnThisHost says whether an address is of a page that this computer serves: one of its
// own names or addresses, or the loopback.
func OnThisHost(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	name := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(name); err == nil {
		if ip = ip.Unmap().WithZone(""); ip.IsLoopback() || ip.IsUnspecified() {
			return true
		}
		own, _ := net.InterfaceAddrs()
		for _, a := range own {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap() == ip {
				return true
			}
		}
		return false
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		return false
	}
	short, _, _ := strings.Cut(strings.ToLower(host), ".")
	return name == strings.ToLower(host) || name == short || name == short+".local"
}
