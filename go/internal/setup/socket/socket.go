// Package socket is the running warden as install asks it, over its local
// socket.
package socket

import (
	"context"
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/layout"
)

// CallTimeout bounds one request.
const CallTimeout = 30 * time.Second

// Warden is the warden at the data location's socket. A warden that is
// not running, or has not opened its socket yet, answers with an error that
// wraps api.ErrNoWarden.
type Warden struct {
	lay layout.Layout
	clk clock.Clock
}

// New is the warden of the install at lay.
func New(lay layout.Layout, clk clock.Clock) Warden { return Warden{lay, clk} }

// Call asks req and waits for its answer.
func (w Warden) Call(ctx context.Context, req api.Request) (api.Response, error) {
	actx, cancel := clock.WithTimeout(ctx, w.clk, CallTimeout)
	defer cancel()
	conn, err := api.Dial(actx, w.lay.Socket())
	if err != nil {
		return api.Response{}, err
	}
	defer conn.Close()
	// closing the connection ends the read of an answer that does not come
	stop := context.AfterFunc(actx, func() { conn.Close() })
	defer stop()
	resp, err := api.Call(conn, req)
	if err != nil && actx.Err() != nil {
		return api.Response{}, fmt.Errorf("the warden did not answer within %s: %w", CallTimeout, actx.Err())
	}
	return resp, err
}
