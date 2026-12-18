// Package netprobe checks that the backend the services connect to can be reached.
package netprobe

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"nestbox/internal/clock"
)

// probeAddr is the backend the services connect to.
const probeAddr = "api.anthropic.com:443"

// DefaultTimeout bounds one probe.
const DefaultTimeout = 10 * time.Second

// TLSProber completes a TLS handshake with Addr and closes the connection
// without sending application data (the probe only sets up an
// encrypted connection). The certificate is verified, so a captive portal or an
// intercepting box counts as unreachable.
type TLSProber struct {
	Addr    string        // host:port; probeAddr when empty
	Timeout time.Duration // DefaultTimeout when 0
	TLS     *tls.Config   // nil: system roots; tests pass their own roots
	Clock   clock.Clock   // the clock the timeout runs on; the real one when nil
}

// Probe returns nil when the handshake completed in time.
func (p TLSProber) Probe(ctx context.Context, proxy string) error {
	addr := p.Addr
	if addr == "" {
		addr = probeAddr
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("probe %s: %w", addr, err)
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	clk := p.Clock
	if clk == nil {
		clk = clock.Real()
	}
	ctx, cancel := clock.WithTimeout(ctx, clk, timeout)
	defer cancel()
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("probe %s: %w", addr, err)
	}
	conn, err := dialVia(ctx, addr, proxy)
	if err != nil {
		return probeErr(addr, timeout, err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	cfg := &tls.Config{}
	if p.TLS != nil {
		cfg = p.TLS.Clone()
	}
	if cfg.ServerName == "" {
		cfg.ServerName = host
	}
	tc := tls.Client(conn, cfg)
	if err := tc.HandshakeContext(ctx); err != nil {
		return probeErr(addr, timeout, err)
	}
	_ = tc.Close()
	return nil
}

func probeErr(addr string, timeout time.Duration, err error) error {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) ||
		(errors.As(err, &ne) && ne.Timeout()) {
		return fmt.Errorf("probe %s: timeout after %v: %w", addr, timeout, err)
	}
	return fmt.Errorf("probe %s: %w", addr, err)
}

// dialVia connects to addr directly, or through an HTTP(S) proxy with
// CONNECT.
func dialVia(ctx context.Context, addr, proxy string) (net.Conn, error) {
	var d net.Dialer
	if proxy == "" {
		return d.DialContext(ctx, "tcp", addr)
	}
	u, err := parseProxy(proxy)
	if err != nil {
		return nil, err
	}
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, fmt.Errorf("proxy %s: %w", u.Host, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if u.Scheme == "https" {
		tc := tls.Client(conn, &tls.Config{ServerName: u.Hostname()})
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("proxy %s: %w", u.Host, err)
		}
		conn = tc
	}
	req := "CONNECT " + addr + " HTTP/1.1\r\nHost: " + addr + "\r\n"
	if u.User != nil {
		pass, _ := u.User.Password()
		req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+pass)) + "\r\n"
	}
	req += "\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		conn.Close()
		return nil, fmt.Errorf("proxy %s: %w", u.Host, err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("proxy %s: %w", u.Host, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("proxy %s refused the tunnel: %s", u.Host, resp.Status)
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

// parseProxy accepts "http://user:pass@host:port", "https://host:port" and a
// bare "host:port" (read as http).
func parseProxy(proxy string) (*url.URL, error) {
	if !strings.Contains(proxy, "://") {
		proxy = "http://" + proxy
	}
	u, err := url.Parse(proxy)
	if err != nil {
		return nil, fmt.Errorf("proxy: %w", err)
	}
	switch u.Scheme {
	case "http", "https":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("proxy %q has no host", proxy)
	}
	if u.Port() == "" {
		port := "80"
		if u.Scheme == "https" {
			port = "443"
		}
		u.Host = net.JoinHostPort(u.Hostname(), port)
	}
	return u, nil
}

// bufferedConn returns bytes the proxy reply reader already buffered first.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(b []byte) (int, error) { return c.r.Read(b) }
