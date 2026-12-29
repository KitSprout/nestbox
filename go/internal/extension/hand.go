package extension

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

// Handing is one thing nestbox hands to an extension by itself, by running
// the extension's program with it on standard input: an item of the inbox or
// the report of the host.
type Handing struct {
	Extension string
	// Entry finds in the manifest what is run for it and how long that may
	// take; refused says why there is nothing.
	// Needs is the capability it is for: while that is passed over, it waits.
	Needs string
	Entry func(m *manifest.Manifest) (run []string, limit time.Duration, refused string)
	Input []byte
	// Item are the variables that tell of an item (Run.Item).
	Item map[string]string
	// Log gets what is wrong and is no part of the outcome; it may be nil.
	Log *logx.Logger
}

// End is how a try to hand something over ended.
type End int

const (
	Later   End = iota // not now: tried again after a wait
	Done               // handed over
	Fault              // the program failed
	Refused            // the extension takes no such thing any more
)

// Outcome is the end of a try with its reason.
type Outcome struct {
	End    End
	Reason string
}

// waits are the times before something is handed over again; the last
// repeats.
//
//nestbox:fixed ext_item_retry
var waits = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}

// WaitAfter is the wait after the try numbered n, from 1.
func WaitAfter(n int) time.Duration { return waits[min(max(n, 1), len(waits))-1] }

// Do hands it over once to the extension as row finds it once nobody changes it, the
// program run with environ, and says how that ended.
func (h Handing) Do(ctx context.Context, lay layout.Layout, row func(name string) (Row, bool), version string, clk clock.Clock, environ []string) Outcome {
	host := manifest.ThisHost(version)
	host.LookPath = manifest.LookPathIn(environ)
	release, err := TryLockExtension(lay, h.Extension)
	if err != nil {
		return Outcome{Later, "it is being updated"}
	}
	release()
	r, there := row(h.Extension)
	if !there {
		return Outcome{Later, "it is not installed"}
	}
	x := Look(lay, host, h.Extension, r)
	if x.Problem != "" {
		return Outcome{Later, x.Problem}
	}
	if why := x.passedOver(h.Needs); why != "" {
		return Outcome{Later, why}
	}
	run, limit, refused := h.Entry(x.Manifest)
	if refused != "" {
		return Outcome{Refused, refused}
	}
	if missing := manifest.FilesOf(manifest.Command{Run: run}, x.Dir, host, x.Env.Dirs(x.Dir)); len(missing) > 0 {
		return Outcome{Later, missing[0]}
	}
	res, err := Run{Ext: x, Command: manifest.Command{Run: run}, Caller: ByNestbox, Dir: lay.ExtensionData(h.Extension), Environ: environ,
		Stdin: bytes.NewReader(h.Input), Item: h.Item, Apart: true, Timeout: limit, Clock: clk, LookPath: host.LookPath}.Do(ctx)
	if res.KillErr != nil {
		h.Log.WarnErr("extension.run", logx.Code(res.KillErr, "kill_failed"), "what the extension's program had started could not be ended", "extension", h.Extension)
	}
	return outcome(res, err, limit)
}

// outcome reads how a run ended.
func outcome(res Result, err error, limit time.Duration) Outcome {
	why := firstLine(res.Reason())
	var over *OutputError
	switch {
	case errors.As(err, &over): // it ended with 0; what it prints is not used
		return Outcome{End: Done}
	case err != nil:
		return Outcome{Later, err.Error()} // it did not start
	case res.TimedOut:
		return Outcome{Fault, fmt.Sprintf("it did not end within %s", limit)}
	case res.Stopped:
		return Outcome{Later, "it was stopped"}
	case res.Code == 0:
		return Outcome{End: Done}
	case res.Code == ExitOffline:
		return Outcome{Later, orElse(why, "it cannot reach the outside")}
	case res.Code == ExitLater:
		return Outcome{Later, orElse(why, "it asked to be tried again")}
	}
	return Outcome{Fault, orElse(why, "its program failed and gave no reason")}
}

// reasonMax is how many characters are kept of the reason a program gives and
// of the note of a progress, the mark of a cut among them.
//
//nestbox:fixed ext_reason_max
const reasonMax = 300

// firstLine is the first line of what a program said, cut.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return CutReason(s)
}

// CutReason is a line as it is kept, ending in "..." where it was longer.
func CutReason(line string) string {
	const mark = "..."
	if r := []rune(line); len(r) > reasonMax {
		return string(r[:reasonMax-len(mark)]) + mark
	}
	return line
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}
