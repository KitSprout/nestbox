package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// HealthRecheck is how old an answer of a health check is when a look has it run again,
// and the shortest interval at which it runs by itself.
//
//nestbox:fixed ext_health_recheck
const HealthRecheck = time.Minute

// healthLook is the word for a check that runs when somebody looks.
const healthLook = "look"

// HealthEveryText is when the health check runs as JSON has it: look, or such as 10m.
func HealthEveryText(every time.Duration) string {
	if every == 0 {
		return healthLook
	}
	return textfmt.Duration(every)
}

// HealthEveryShown is the same in words.
func HealthEveryShown(every time.Duration) string {
	if every == 0 {
		return "when it is looked at"
	}
	return "every " + textfmt.Span(every)
}

// ParseHealthEvery reads look or an interval.
func ParseHealthEvery(text string) (time.Duration, error) {
	if text = strings.TrimSpace(text); text == healthLook {
		return 0, nil
	}
	d, err := settings.ParseDuration(text)
	switch {
	case err != nil:
		return 0, fmt.Errorf("%q is neither look nor a duration, such as 10m or 1h", text)
	case d < HealthRecheck:
		return 0, fmt.Errorf("the shortest interval is %s", textfmt.Span(HealthRecheck))
	}
	return d, nil
}

// HasCheck says whether the extension has a health check that can be run now.
func HasCheck(x *Installed) bool {
	return x.Manifest != nil && x.Manifest.Health != nil && x.Problem == ""
}

// Check runs the health check of the extension once, with environ, and gives what it
// says; false where it was stopped, or cannot be run.
func Check(ctx context.Context, lay layout.Layout, x *Installed, clk clock.Clock, environ []string) (Health, bool) {
	if !HasCheck(x) {
		return Health{}, false
	}
	h := x.Manifest.Health
	limit := h.Timeout
	if limit == 0 {
		limit = manifest.QueryTimeout
	}
	environ = FirstInPath(environ, []string{filepath.Dir(lay.Bin())})
	res, err := Run{Layout: lay, Ext: x, Command: manifest.Command{Run: h.Run}, Caller: ByNestbox, Dir: lay.ExtensionData(x.Name), Environ: environ,
		Apart: true, Timeout: limit, Clock: clk, LookPath: manifest.LookPathIn(environ)}.Do(ctx)
	if res.Stopped {
		return Health{}, false
	}
	said := Health{State: HealthProblem, At: clock.Calendar(clk.Now()).UTC()}
	var over *OutputError
	switch got, ok := readHealth(res.Stdout); {
	case res.TimedOut:
		said.Message = "no answer"
	case err != nil && !errors.As(err, &over):
		said.Message = "its health check could not be started: " + ack.Reason(err.Error())
	case ok:
		said.State, said.Message = got.State, got.Message
	default:
		said.Message = "its health check gave no answer that can be read"
		if why := ack.Reason(res.Reason()); why != "" {
			said.Message = "its health check failed: " + why
		}
	}
	said.Message = ack.Line(said.Message)
	return said, true
}

// readHealth reads what a health check printed.
func readHealth(out []byte) (h Health, ok bool) {
	var said struct {
		State, Message string
	}
	if json.Unmarshal(out, &said) != nil || said.State != HealthOK && said.State != HealthProblem {
		return Health{}, false
	}
	return Health{State: said.State, Message: said.Message}, true
}
