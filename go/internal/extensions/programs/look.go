package programs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
)

// Looked is how a run that looks for messages ended.
type Looked struct {
	// Unready says that nothing was run, since the extension cannot be run now, and Stopped
	// that nestbox ended the run: neither counts as one.
	Unready, Stopped bool
	// Reason is why nothing of what it printed counts; "" when it ended well.
	Reason string
	Found  []Found
	// Refused is what is wrong with the first line that is no message, and More how many
	// more there are.
	Refused string
	More    int
}

// Found is one message that it printed.
type Found struct {
	Own string // the id that the extension gave it, by which a person is told of it too
	envelope.Envelope
}

// Look runs the program of the extension that looks for messages once, with environ, to find
// what came since the time given; zero for the first run.
func Look(ctx context.Context, lay layout.Layout, x *extform.Installed, host manifest.Host, clk clock.Clock, environ []string, since time.Time, log *logx.Logger) Looked {
	if x.Problem != "" || x.Manifest == nil || x.Manifest.Fetch == nil {
		return Looked{Unready: true}
	}
	run := manifest.Command{Run: x.Manifest.Fetch.Run}
	if len(manifest.FilesOf(run, x.Dir, host, x.Env.Dirs(x.Dir))) > 0 {
		return Looked{Unready: true} // its state names what is missing
	}
	limit := x.Manifest.Fetch.Limit()
	environ = extrun.FirstInPath(environ, []string{filepath.Dir(lay.Bin())})
	res, err := Run{Layout: lay, Ext: x, Command: run, Caller: ByNestbox, Dir: lay.ExtensionData(x.Name), Environ: environ, Since: since,
		Apart: true, Timeout: limit, Clock: clk, LookPath: host.LookPath}.Do(ctx)
	if res.KillErr != nil {
		log.WarnErr("extension.run", logx.Code(res.KillErr, "kill_failed"), "what the extension's program had started could not be ended", "extension", x.Name)
	}
	switch {
	case res.Stopped:
		return Looked{Stopped: true}
	case res.TimedOut:
		return Looked{Reason: fmt.Sprintf("it did not end within %s", limit)}
	case err != nil: // it did not start, or printed more than is kept
		return Looked{Reason: ack.Line(err.Error())}
	case res.Code != 0:
		return Looked{Reason: orElse(ack.Line(res.Reason()), "its program failed and gave no reason")}
	}
	return messages(res.Stdout)
}

// messages reads what the program printed: a request to send to each line. The last line
// needs no end, as an object that is cut off does not read.
func messages(out []byte) (l Looked) {
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	refuse := func(name, why string) {
		if l.Refused == "" {
			l.Refused = Refusal(name, why)
		} else {
			l.More++
		}
	}
	r := envelope.NewReader(bytes.NewReader(out))
	for n := 1; ; n++ {
		e, refused, err := r.Next()
		if errors.Is(err, io.EOF) {
			return l
		}
		name := fmt.Sprintf("message %d", n)
		if err != nil {
			refuse(name, err.Error())
			return l
		}
		send, is := e.Body.(*envelope.Send)
		switch {
		case refused != nil:
			refuse(name, refused.Message)
		case !is:
			refuse(name, "it is of the type "+e.Type+", and a run that looks for messages prints send alone")
		case send.SourceMsgID == "":
			refuse(name, "source_msg_id is missing, by which one that is found twice comes in once")
		default:
			l.Found = append(l.Found, Found{Own: send.SourceMsgID, Envelope: e})
		}
	}
}

// nameMax is how many characters are told of a message's own id.
const nameMax = 80

// Refusal says in one line which message was refused, and why.
func Refusal(name, why string) string {
	name = ack.Line(name)
	if r := []rune(name); len(r) > nameMax {
		name = string(r[:nameMax]) + "..."
	}
	return ack.Cut(name + ": " + ack.Line(why))
}
