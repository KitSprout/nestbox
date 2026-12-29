package extension

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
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
	// Input is what its program reads on standard input. Form, where it is set, makes that
	// for the interface that the manifest is written for.
	Input []byte
	Form  func(number int) ([]byte, error)
	// Item are the variables that tell of an item, by their names after
	// NESTBOX_EXT_ITEM_.
	Item map[string]string
	// Words are the first words of nestbox's own commands: one that has such a name rests.
	Words []string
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

// Said is the outcome as the contract has it, of a thing that the extension still takes.
func (o Outcome) Said() ack.Said {
	return ack.Said{Outcome: map[End]string{Later: envelope.OutcomeLater, Done: envelope.OutcomeDone, Fault: envelope.OutcomeFailed}[o.End], Reason: o.Reason}
}

// OutcomeOf is what the extension said as an outcome.
func OutcomeOf(said ack.Said) Outcome {
	return Outcome{End: map[string]End{envelope.OutcomeLater: Later, envelope.OutcomeDone: Done, envelope.OutcomeFailed: Fault}[said.Outcome], Reason: said.Reason}
}

// Hand hands h over once to the extension as row finds it, the
// program run with environ, and says how that ended.
func Hand(ctx context.Context, lay layout.Layout, h Handing, row func(name string) (Row, bool), version string, clk clock.Clock, environ []string) Outcome {
	host := manifest.ThisHost(version)
	host.LookPath, host.Words = manifest.LookPathIn(environ), h.Words
	r, there := row(h.Extension)
	if !there {
		return Outcome{End: Later, Reason: "it is not installed"}
	}
	x := Look(lay, host, h.Extension, r)
	if x.Problem != "" {
		return Outcome{End: Later, Reason: x.Problem}
	}
	if why := PassedOver(x, h.Needs); why != "" {
		return Outcome{End: Later, Reason: why}
	}
	run, limit, refused := h.Entry(x.Manifest)
	if refused != "" {
		return Outcome{End: Refused, Reason: refused}
	}
	if len(run) == 0 {
		return Outcome{End: Later, Reason: "its background service, which takes it, is off"}
	}
	if missing := manifest.FilesOf(manifest.Command{Run: run}, x.Dir, host, x.Env.Dirs(x.Dir)); len(missing) > 0 {
		return Outcome{End: Later, Reason: missing[0]}
	}
	input := h.Input
	if h.Form != nil {
		var err error
		if input, err = h.Form(x.Manifest.Interface); err != nil {
			return Outcome{End: Fault, Reason: err.Error()}
		}
	}
	if x.Manifest.Interface > 1 { // it can answer with nestbox api
		environ = FirstInPath(environ, []string{filepath.Dir(lay.Bin())})
	}
	res, err := Run{Layout: lay, Ext: x, Command: manifest.Command{Run: run}, Caller: ByNestbox, Dir: lay.ExtensionData(h.Extension), Environ: environ,
		Stdin: bytes.NewReader(input), Item: h.Item, Apart: true, Timeout: limit, Clock: clk, LookPath: host.LookPath}.Do(ctx)
	if res.KillErr != nil {
		h.Log.WarnErr("extension.run", logx.Code(res.KillErr, "kill_failed"), "what the extension's program had started could not be ended", "extension", h.Extension)
	}
	return outcome(res, err, limit)
}

// outcome reads how a run ended.
func outcome(res Result, err error, limit time.Duration) Outcome {
	why := ack.Reason(res.Reason())
	var over *OutputError
	switch {
	case errors.As(err, &over): // it ended with 0; what it prints is not used
		return Outcome{End: Done}
	case err != nil:
		return Outcome{End: Later, Reason: err.Error()} // it did not start
	case res.TimedOut:
		return Outcome{End: Fault, Reason: fmt.Sprintf("it did not end within %s", limit)}
	case res.Stopped:
		return Outcome{End: Later, Reason: "it was stopped"}
	case res.Code == 0:
		return Outcome{End: Done}
	case res.Code == ExitOffline:
		return Outcome{End: Later, Reason: orElse(why, "it cannot reach the outside")}
	case res.Code == ExitLater:
		return Outcome{End: Later, Reason: orElse(why, "it asked to be tried again")}
	}
	return Outcome{End: Fault, Reason: orElse(why, "its program failed and gave no reason")}
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}
