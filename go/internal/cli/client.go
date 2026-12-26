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
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	switchfiles "nestbox/internal/switching"
	"nestbox/internal/textfmt"
)

// dialTimeout bounds the connect to a socket that exists.
const dialTimeout = 5 * time.Second

// Fixed values: how long a command waits for the warden's answer once the
// request is sent. The warden answers in moments, so a longer silence means
// its loop is stalled, and the command says so instead of waiting for ever.
const (
	// answerTimeout bounds the answer to any request but a confirmation.
	answerTimeout = 30 * time.Second
	// confirmAnswerTimeout bounds the answer to a confirmation, which the
	// warden answers only once the change is applied.
	confirmAnswerTimeout = 10 * time.Minute
	// reportAnswerTimeout bounds an answer that waits for the tokens to be
	// counted and for an extension's program to end.
	reportAnswerTimeout = time.Hour
)

// socketClient talks to the warden's socket, one connection for each
// request.
type socketClient struct {
	lay layout.Layout
	clk clock.Clock
}

// NewClient returns the client of the warden at the data location's socket.
// A warden that does not run, a host without nestbox and a socket that
// belongs to another user each come back as an *api.Error saying so, with
// the exit code the command ends with. While nestbox switches to another
// version, a warden that is not there is told as that.
func NewClient(l layout.Layout) console.Client { return socketClient{l, clock.Real()} }

func (c socketClient) Call(req api.Request) (api.Response, error) {
	wait := answerTimeout
	switch req.Op {
	case opConfirm:
		wait = confirmAnswerTimeout
	case extension.OpReport, extension.OpReportSend, extension.OpReportTried:
		wait = reportAnswerTimeout
	}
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
		return api.Response{}, c.wardenDown("The nestbox warden stopped while it was answering; it is probably restarting.",
			"Run the command again in a few seconds.")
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
	return c.wardenDown(fmt.Sprintf("The nestbox warden accepted the request but did not answer within %s.", wait),
		"See "+c.keeperLog()+".")
}

// wardenDown is the error of a command that found no warden to answer it,
// with what happened and where to look. While the switch's journal says that
// nestbox is switching to another version, that is what happened; a journal
// that cannot be read says nothing.
func (c socketClient) wardenDown(message, where string) *api.Error {
	if j, err := switchfiles.Read(c.lay.SwitchJournal()); err == nil && j.Under() {
		message, where = fmt.Sprintf("nestbox is updating to %s (%s).", j.To, j.Stage), ""
	}
	return &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: message, Where: where}
}

// keeperLog is the keeper's log, the place to look when the warden does not
// answer, written as a person writes a path under the home folder.
func (c socketClient) keeperLog() string { return textfmt.HomePath(c.lay.KeeperLog(), c.lay.Home) }

func (c socketClient) dialError(err error) error {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return &api.Error{Code: console.CodeOtherUser, Exit: api.ExitNotAllowed,
			Message: "The warden's socket belongs to another user.",
			Where:   "Run nestbox as the user who installed it."}
	case errors.Is(err, api.ErrNoWarden):
		if _, serr := os.Stat(c.lay.Data); serr != nil {
			return &api.Error{Code: console.CodeNotInstalled, Exit: api.ExitWardenDown,
				Message: "nestbox is not installed on this host.", Where: "Run 'nestbox install' to install it."}
		}
		return c.wardenDown("The nestbox warden is not running.",
			"Try again in a minute; if it is still not running, see "+c.keeperLog()+".")
	}
	return &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown,
		Message: "The nestbox warden cannot be reached: " + err.Error() + ".", Where: "See " + c.keeperLog() + "."}
}
