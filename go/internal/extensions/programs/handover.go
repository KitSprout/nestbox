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

// readied is what runs for h of an extension that can be run now.
type readied struct {
	x     *extform.Installed
	host  manifest.Host
	run   []string
	limit time.Duration
}

// ready finds the extension as row has it and what runs for h; else how a try ends without
// anything run. Of an extension that can be run, but runs nothing for h, that is Elsewhere.
func ready(lay layout.Layout, h extform.Handing, row func(name string) (extform.Row, bool), version string, environ []string) (readied, *extform.Outcome) {
	not := func(why string) (readied, *extform.Outcome) {
		return readied{}, &extform.Outcome{End: extform.Later, Reason: why, Unready: true}
	}
	host := manifest.ThisHost(version)
	host.LookPath, host.Words = manifest.LookPathIn(environ), h.Words
	r, there := row(h.Extension)
	if !there {
		return not("it is not installed")
	}
	x := disk.Look(lay, host, h.Extension, r)
	if x.Problem != "" {
		return not(x.Problem)
	}
	if why := PassedOver(x, h.Needs); why != "" {
		return not(why)
	}
	run, limit, refused := h.Entry(x.Manifest)
	if refused != "" {
		return readied{}, &extform.Outcome{End: extform.Refused, Reason: refused}
	}
	if why := elsewhere(x, run); why != "" {
		return readied{}, &extform.Outcome{End: extform.Later, Reason: why, Unready: true, Elsewhere: true}
	}
	if missing := manifest.FilesOf(manifest.Command{Run: run}, x.Dir, host, x.Env.Dirs(x.Dir)); len(missing) > 0 {
		return not(missing[0])
	}
	return readied{x, host, run, limit}, nil
}

// elsewhere says what else than a program takes something of the extension; "" where one is
// run.
func elsewhere(x *extform.Installed, run []string) string {
	switch {
	case x.OverChannel():
		return "its background service takes it"
	case len(run) > 0:
		return ""
	case x.HasChannel():
		return "its background service, which takes it, is off"
	}
	return "its own program asks for it"
}

// Ready says whether a try to hand h over would come to run something, or to refuse it, now,
// or that the extension takes it otherwise.
func Ready(lay layout.Layout, h extform.Handing, row func(name string) (extform.Row, bool), version string, environ []string) bool {
	_, not := ready(lay, h, row, version, environ)
	return not == nil || !not.Unready || not.Elsewhere
}

// Hand hands h over once to the extension as row finds it, the
// program run with environ, and says how that ended.
func Hand(ctx context.Context, lay layout.Layout, h extform.Handing, row func(name string) (extform.Row, bool), version string, clk clock.Clock, environ []string) extform.Outcome {
	of, not := ready(lay, h, row, version, environ)
	if not != nil {
		return *not
	}
	x, host, run, limit := of.x, of.host, of.run, of.limit
	input, err := h.Form(x.Manifest.Interface)
	if err != nil {
		return extform.Outcome{End: extform.Fault, Reason: err.Error()}
	}
	if x.Manifest.Interface > 1 { // it can answer with nestbox api
		environ = extrun.FirstInPath(environ, []string{filepath.Dir(lay.Bin())})
	}
	var item map[string]string
	if h.Item != nil {
		item = h.Item(x.Manifest.Interface)
	}
	res, err := Run{Layout: lay, Ext: x, Command: manifest.Command{Run: run}, Caller: ByNestbox, Dir: lay.ExtensionData(h.Extension), Environ: environ,
		Stdin: bytes.NewReader(input), Item: item, Apart: true, Timeout: limit, Clock: clk, LookPath: host.LookPath}.Do(ctx)
	if res.KillErr != nil {
		h.Log.WarnErr("extension.run", logx.Code(res.KillErr, "kill_failed"), "what the extension's program had started could not be ended", "extension", h.Extension)
	}
	return outcome(res, err, limit, x.Manifest.Interface)
}

// outcome reads how a run ended.
func outcome(res extrun.Result, err error, limit time.Duration, number int) extform.Outcome {
	why := ack.Reason(res.Reason())
	if number > 1 {
		why = ack.Line(res.Reason())
	}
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
