package programs

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
)

// HasCheck says whether the extension has a health check that can be run now.
func HasCheck(x *extform.Installed) bool {
	return x.Manifest != nil && x.Manifest.Health != nil && x.Problem == ""
}

// Check runs the health check of the extension once, with environ, and gives what it
// says; false where it was stopped, or cannot be run.
func Check(ctx context.Context, lay layout.Layout, x *extform.Installed, clk clock.Clock, environ []string) (extform.Health, bool) {
	if !HasCheck(x) {
		return extform.Health{}, false
	}
	h := x.Manifest.Health
	limit := h.Timeout
	if limit == 0 {
		limit = manifest.QueryTimeout
	}
	environ = extrun.FirstInPath(environ, []string{filepath.Dir(lay.Bin())})
	res, err := Run{Layout: lay, Ext: x, Command: manifest.Command{Run: h.Run}, Caller: ByNestbox, Dir: lay.ExtensionData(x.Name), Environ: environ,
		Apart: true, Timeout: limit, Clock: clk, LookPath: manifest.LookPathIn(environ)}.Do(ctx)
	if res.Stopped {
		return extform.Health{}, false
	}
	said := extform.Health{State: extform.HealthProblem, At: clock.Calendar(clk.Now()).UTC()}
	var over *extrun.OutputError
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
func readHealth(out []byte) (h extform.Health, ok bool) {
	var said struct {
		State, Message string
	}
	if json.Unmarshal(out, &said) != nil || said.State != extform.HealthOK && said.State != extform.HealthProblem {
		return extform.Health{}, false
	}
	return extform.Health{State: said.State, Message: said.Message}, true
}
