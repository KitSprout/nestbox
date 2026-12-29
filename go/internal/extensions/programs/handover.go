package programs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
)

// Hand hands h over once to the extension as row finds it, the
// program run with environ, and says how that ended.
func Hand(ctx context.Context, lay layout.Layout, h extform.Handing, row func(name string) (extform.Row, bool), version string, clk clock.Clock, environ []string) extform.Outcome {
	host := manifest.ThisHost(version)
	host.LookPath, host.Words = manifest.LookPathIn(environ), h.Words
	r, there := row(h.Extension)
	if !there {
		return extform.Outcome{End: extform.Later, Reason: "it is not installed"}
	}
	x := disk.Look(lay, host, h.Extension, r)
	if x.Problem != "" {
		return extform.Outcome{End: extform.Later, Reason: x.Problem}
	}
	if why := PassedOver(x, h.Needs); why != "" {
		return extform.Outcome{End: extform.Later, Reason: why}
	}
	run, limit, refused := h.Entry(x.Manifest)
	if refused != "" {
		return extform.Outcome{End: extform.Refused, Reason: refused}
	}
	if len(run) == 0 {
		return extform.Outcome{End: extform.Later, Reason: "its background service, which takes it, is off"}
	}
	if missing := manifest.FilesOf(manifest.Command{Run: run}, x.Dir, host, x.Env.Dirs(x.Dir)); len(missing) > 0 {
		return extform.Outcome{End: extform.Later, Reason: missing[0]}
	}
	input := h.Input
	if h.Form != nil {
		var err error
		if input, err = h.Form(x.Manifest.Interface); err != nil {
			return extform.Outcome{End: extform.Fault, Reason: err.Error()}
		}
	}
	if x.Manifest.Interface > 1 { // it can answer with nestbox api
		environ = extrun.FirstInPath(environ, []string{filepath.Dir(lay.Bin())})
	}
	res, err := Run{Layout: lay, Ext: x, Command: manifest.Command{Run: run}, Caller: ByNestbox, Dir: lay.ExtensionData(h.Extension), Environ: environ,
		Stdin: bytes.NewReader(input), Item: h.Item, Apart: true, Timeout: limit, Clock: clk, LookPath: host.LookPath}.Do(ctx)
	if res.KillErr != nil {
		h.Log.WarnErr("extension.run", logx.Code(res.KillErr, "kill_failed"), "what the extension's program had started could not be ended", "extension", h.Extension)
	}
	return outcome(res, err, limit)
}

// outcome reads how a run ended.
func outcome(res extrun.Result, err error, limit time.Duration) extform.Outcome {
	why := ack.Reason(res.Reason())
	var over *extrun.OutputError
	switch {
	case errors.As(err, &over): // it ended with 0; what it prints is not used
		return extform.Outcome{End: extform.Done}
	case err != nil:
		return extform.Outcome{End: extform.Later, Reason: err.Error()} // it did not start
	case res.TimedOut:
		return extform.Outcome{End: extform.Fault, Reason: fmt.Sprintf("it did not end within %s", limit)}
	case res.Stopped:
		return extform.Outcome{End: extform.Later, Reason: "it was stopped"}
	case res.Code == 0:
		return extform.Outcome{End: extform.Done}
	case res.Code == extrun.ExitOffline:
		return extform.Outcome{End: extform.Later, Reason: orElse(why, "it cannot reach the outside")}
	case res.Code == extrun.ExitLater:
		return extform.Outcome{End: extform.Later, Reason: orElse(why, "it asked to be tried again")}
	}
	return extform.Outcome{End: extform.Fault, Reason: orElse(why, "its program failed and gave no reason")}
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}
