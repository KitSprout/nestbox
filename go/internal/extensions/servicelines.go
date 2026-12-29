package extensions

import (
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// KindOfService is the kind of the extensions' background services: it runs a
// program of its own, not Claude Code, so nobody's session is in it and it is
// neither judged online nor ever idle.
var KindOfService = decl.ServiceKind{Name: ipc.KindExtension, Doc: "An extension's background program.", SpecAtOnce: true,
	StatusField: "extensions"}

// ServiceStopWait bounds how long a stop before an update waits for the
// service to end: its grace, then a little for the keeper to say so.
const ServiceStopWait = ipc.StopGrace + 10*time.Second

// ServiceLinesShown is how many of a running service's last lines
// nestbox extensions -v shows.
const ServiceLinesShown = 5

// Lines are text's lines, the empty ones left out.
func Lines(text string) []string {
	var out []string
	for l := range strings.SplitSeq(text, "\n") {
		if l = strings.TrimRight(l, "\r \t"); l != "" {
			out = append(out, l)
		}
	}
	return out
}
