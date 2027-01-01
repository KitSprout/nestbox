package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"
)

// ErrNoWarden wraps a dial's error when nothing listens on the socket: the
// warden is not running, or has not opened its socket yet. It also wraps
// ErrNotSent, since no request went out.
var ErrNoWarden = errors.New("nestbox's background process is not answering")

// Dial connects to the warden's local socket at path. The context's end
// stops the connect; its deadline is not handed to the network layer, which
// would read it on the real clock, while a deadline set on an injected clock
// ends the context through Done like any cancel. The caller bounds each Call
// on the connection itself (by closing it when its own deadline passes).
func Dial(ctx context.Context, path string) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(noDeadline{ctx}, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w: %w", ErrNoWarden, ErrNotSent, err)
	}
	return conn, nil
}

// noDeadline is a context without a deadline, ended only through Done.
type noDeadline struct{ context.Context }

func (noDeadline) Deadline() (time.Time, bool) { return time.Time{}, false }
