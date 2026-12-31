package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/apicmd"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/textfmt"
)

// dialTimeout bounds the connect to a socket that exists.
const dialTimeout = 5 * time.Second

// The answers that take longer than api.AnswerWait.
const (
	// confirmAnswerTimeout bounds the answer to a confirmation, which the
	// warden answers only once the change is applied.
	confirmAnswerTimeout = 10 * time.Minute
	// reportAnswerTimeout bounds an answer that waits for the tokens to be
	// counted and for an extension's program to end.
	reportAnswerTimeout = time.Hour
)

// answerWait is how long the answer to a request is waited for.
func answerWait(req api.Request) time.Duration {
	wait := api.AnswerWait
	switch req.Op {
	case opConfirm:
		wait = confirmAnswerTimeout
	case extform.OpReport, extform.OpReportSend, extform.OpReportTried:
		wait = reportAnswerTimeout
	case extform.OpRequest: // one that asks for items can wait for them
		wait += apicmd.WaitOf(req.Args)
	case extform.OpLook: // a version may be fetched for it
		wait = extform.FetchLimit + api.AnswerWait
	}
	return wait
}

// socketClient talks to the warden's socket, one connection for each
// request.
type socketClient struct {
	lay layout.Layout
	clk clock.Clock
}

// NewClient returns the client of the warden at the data location's socket.
// A warden that does not run, a host without nestbox and a socket that
// belongs to another user each come back as an *api.Error saying so, with
// the exit code the command ends with.
func NewClient(l layout.Layout) console.Client { return socketClient{l, clock.Real()} }

func (c socketClient) Call(req api.Request) (api.Response, error) {
	wait := answerWait(req)
	// The wait for the answer is counted from the start of the request; the
	// connect has its own, shorter bound inside it.
	actx, acancel := clock.WithTimeout(context.Background(), c.clk, wait)
	defer acancel()
	dctx, dcancel := clock.WithTimeout(actx, c.clk, dialTimeout)
	conn, err := api.Dial(dctx, c.lay.Socket())
	dcancel()
	if err != nil {
		return api.Response{}, c.dialError(err)
	}
	defer conn.Close()
	// Closing the connection ends the read of an answer that does not come.
	stop := context.AfterFunc(actx, func() { conn.Close() })
	defer stop()
	resp, err := api.Call(conn, req)
	if err != nil && actx.Err() != nil {
		return api.Response{}, c.noAnswer(req, wait)
	}
	// The warden went away with the request in hand (it restarts): not
	// running, as far as this command can tell. A confirmation's outcome is
	// unknown, so it keeps the plain error the confirm flow follows.
	if err != nil && req.Op != opConfirm && !errors.Is(err, api.ErrNotSent) &&
		(errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)) {
		return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown,
			Message: "nestbox's background process stopped while it was answering; it is probably restarting.",
			Where:   "Run the command again in a few seconds."}
	}
	return resp, err
}

// noAnswer is the error of a request the warden accepted and did not answer
// in time. A confirmation's outcome is unknown, so it comes back as a plain
// error, which the confirm flow follows by reading the change's state; any
// other request ends with the warden-down exit and where to look.
func (c socketClient) noAnswer(req api.Request, wait time.Duration) error {
	if req.Op == opConfirm {
		return fmt.Errorf("no answer within %s", wait)
	}
	return &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown,
		Message: fmt.Sprintf("nestbox took the request but did not answer within %s.", wait),
		Where:   "See " + c.keeperLog() + "."}
}

// keeperLog is the keeper's log, the place to look when the warden does not
// answer, written as a person writes a path under the home folder.
func (c socketClient) keeperLog() string { return textfmt.HomePath(c.lay.KeeperLog(), c.lay.Home) }

func (c socketClient) dialError(err error) error {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return &api.Error{Code: console.CodeOtherUser, Exit: api.ExitNotAllowed,
			Message: "nestbox's background process belongs to another user.",
			Where:   "Run nestbox as the user who installed it."}
	case errors.Is(err, api.ErrNoWarden):
		if away := fsx.AwayDir(c.lay); away != nil {
			return &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown,
				Message: "nestbox's background process is not running: " + away.Error() + ".", Where: "Bring that place back; nestbox then starts by itself."}
		}
		if _, serr := os.Stat(c.lay.Data); serr != nil {
			return &api.Error{Code: console.CodeNotInstalled, Exit: api.ExitWardenDown,
				Message: "nestbox is not installed on this host.", Where: "Run 'nestbox install' to install it."}
		}
		return &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown,
			Message: "nestbox's background process is not running.",
			Where:   "Try again in a minute; if it is still not running, see " + c.keeperLog() + "."}
	}
	return &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown,
		Message: "nestbox's background process cannot be reached: " + err.Error() + ".", Where: "See " + c.keeperLog() + "."}
}
