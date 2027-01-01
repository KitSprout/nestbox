package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
)

// The limits of every download.
const (
	// downloadSmallTimeout is the limit for a small file: a list of releases,
	// a channel, a manifest, the sums, a signature.
	//
	//nestbox:fixed download_small_timeout
	downloadSmallTimeout = 60 * time.Second
	// downloadFirstByte is an executable's limit until its first byte.
	//
	//nestbox:fixed download_first_byte
	downloadFirstByte = 60 * time.Second
	// downloadStall abandons an executable that receives no data this long.
	//
	//nestbox:fixed download_stall
	downloadStall = 2 * time.Minute
	// downloadRedirectsMax is the most redirects a download follows.
	//
	//nestbox:fixed download_redirects_max
	downloadRedirectsMax = 10
)

// The faults of a download, as Failure.Fault gives them.
const (
	FaultNetwork  = "network"   // the site was not reached, did not serve, or went silent
	FaultMissing  = "missing"   // the site answered that it has no such file
	FaultTooLarge = "too_large" // the file is larger than it may be
	FaultDiffers  = "differs"   // the file is not the one with the SHA-256 asked for
	FaultLocal    = "local"     // this host's own: a folder that cannot be written, a full disk
)

// The codes a failed download carries (logx.CodeOf).
const (
	codeFetchFailed  = "fetch_failed"
	codeHashMismatch = "hash_mismatch"
	codeNoSpace      = "no_space"
)

// Failure is a download that gave no file, and what was at fault.
type Failure struct {
	fault string
	err   error
}

// Fault is one of the Fault values.
func (f *Failure) Fault() string { return f.fault }
func (f *Failure) Error() string { return f.err.Error() }
func (f *Failure) Unwrap() error { return f.err }

// failed marks err with its fault and code.
func failed(fault string, err error) error {
	code := codeFetchFailed
	switch {
	case errors.Is(err, syscall.ENOSPC):
		code = codeNoSpace
	case fault == FaultDiffers:
		code = codeHashMismatch
	}
	return logx.Code(&Failure{fault: fault, err: err}, code)
}

// faultOf is the fault of a failed download, "" for any other error.
func faultOf(err error) string {
	var f *Failure
	if errors.As(err, &f) {
		return f.fault
	}
	return ""
}

// ClientConfig says how a Client reaches the sites.
type ClientConfig struct {
	// HTTP gives its transport when set; else the client makes its own, which
	// goes by the proxy variables of this process.
	HTTP *http.Client
	// AllowHTTP permits http:// (a test's local site only).
	AllowHTTP bool
	Clock     clock.Clock
	// Create makes the new file a download is written to; nil: on the disk.
	Create func(path string) (NewFile, error)
}

// NewFile is a file being written.
type NewFile interface {
	io.WriteCloser
	Chmod(mode fs.FileMode) error
	Sync() error
}

// onDisk is a file on the disk, which is waited for as for any that nestbox writes.
type onDisk struct{ *os.File }

func (f onDisk) Sync() error { return fsx.Flush(f.File) }

// Client is the one way anything is downloaded: over HTTPS alone, at the first
// address and at each redirect, through the user's proxy, within the limits
// above, measured on the injected clock.
type Client struct {
	http      *http.Client
	allowHTTP bool
	clk       clock.Clock
	create    func(path string) (NewFile, error)
}

// NewClient returns the client cfg describes.
func NewClient(cfg ClientConfig) (*Client, error) {
	if cfg.Clock == nil {
		return nil, errors.New("no clock")
	}
	c := &Client{allowHTTP: cfg.AllowHTTP, clk: cfg.Clock, create: cfg.Create}
	if c.create == nil {
		c.create = func(path string) (NewFile, error) {
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return nil, err
			}
			return onDisk{f}, nil
		}
	}
	var transport http.RoundTripper
	if cfg.HTTP != nil {
		transport = cfg.HTTP.Transport
	}
	if transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = http.ProxyFromEnvironment
		transport = t
	}
	c.http = &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > downloadRedirectsMax {
			return fmt.Errorf("more than %d redirects", downloadRedirectsMax)
		}
		return c.permits(req)
	}}
	return c, nil
}

// permits refuses an address that is not HTTPS.
func (c *Client) permits(req *http.Request) error {
	if req.URL.Scheme == "https" || c.allowHTTP && req.URL.Scheme == "http" {
		return nil
	}
	return fmt.Errorf("%s is not an https address", req.URL.Redacted())
}

// get starts a GET of url; the caller closes the body.
func (c *Client) get(ctx context.Context, url string, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, failed(FaultNetwork, err)
	}
	if err := c.permits(req); err != nil {
		return nil, failed(FaultNetwork, err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", "nestbox")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, failed(FaultNetwork, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		fault := FaultNetwork
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			fault = FaultMissing
		}
		return nil, failed(fault, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode))
	}
	return resp, nil
}

// tooLarge is an answer of more than limit bytes.
func tooLarge(url string, limit int64) error {
	return failed(FaultTooLarge, fmt.Errorf("GET %s: larger than %d bytes", url, limit))
}

// Small reads the small file at url whole, at most limit bytes of it, within
// downloadSmallTimeout. header, which may be nil, is sent with the request.
func (c *Client) Small(ctx context.Context, url string, header http.Header, limit int64) ([]byte, error) {
	ctx, cancel := clock.WithTimeout(ctx, c.clk, downloadSmallTimeout)
	defer cancel()
	resp, err := c.get(ctx, url, header)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, failed(FaultNetwork, fmt.Errorf("GET %s: %w", url, err))
	}
	if int64(len(b)) > limit {
		return nil, tooLarge(url, limit)
	}
	return b, nil
}

// File downloads an executable to dest, a new file: at most limit bytes, kept
// only when its SHA-256 is the one asked for. from says where it is and which
// SHA-256 it has. A file that is not the one asked for is fetched once more:
// from is asked again then, with what was wrong. Whatever fails, nothing of the
// download is left at dest. There is no limit for the whole, only
// downloadFirstByte and downloadStall.
func (c *Client) File(ctx context.Context, dest string, limit int64,
	from func(ctx context.Context, wrong error) (url, sha256 string, err error)) error {
	var wrong error
	for {
		url, sum, err := from(ctx, wrong)
		if err != nil {
			return err
		}
		err = c.fetch(ctx, url, sum, dest, limit)
		if fault := faultOf(err); wrong != nil || fault != FaultDiffers && fault != FaultTooLarge {
			return err
		}
		wrong = err
	}
}

// errSilent ends a download that brings no data in time.
var errSilent = errors.New("no data in time, download abandoned")

// fetch is one attempt of File.
func (c *Client) fetch(ctx context.Context, url, sum, dest string, limit int64) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// One timer: first the limit until the first byte, then, set back at every
	// read that brings data, the limit without any.
	timer := c.clk.AfterFunc(downloadFirstByte, func() { cancel(errSilent) })
	defer timer.Stop()
	broken := func(err error) error {
		if context.Cause(ctx) == errSilent { // which net/http gives as a plain cancel
			err = errSilent
		}
		return failed(FaultNetwork, fmt.Errorf("GET %s: %w", url, err))
	}
	resp, err := c.get(ctx, url, nil)
	if err != nil {
		if context.Cause(ctx) == errSilent {
			return broken(err)
		}
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength > limit {
		return tooLarge(url, limit)
	}
	f, err := c.create(dest)
	if err != nil {
		return failed(FaultLocal, err)
	}
	kept := false
	defer func() {
		if !kept {
			_ = f.Close()
			_ = os.Remove(dest)
		}
	}()
	h := sha256.New()
	body := &bodyReader{r: io.LimitReader(resp.Body, limit+1), onData: func() { timer.Reset(downloadStall) }}
	n, err := io.Copy(io.MultiWriter(f, h), body)
	switch {
	case body.err != nil && errors.Is(err, body.err):
		return broken(err)
	case err != nil:
		return failed(FaultLocal, err)
	case n > limit:
		return tooLarge(url, limit)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != strings.ToLower(sum) {
		return failed(FaultDiffers, fmt.Errorf("GET %s: %d bytes with the SHA-256 %s, not %s", url, n, got, sum))
	}
	if err := errors.Join(f.Chmod(0o755), f.Sync()); err != nil {
		return failed(FaultLocal, err)
	}
	if err := f.Close(); err != nil {
		return failed(FaultLocal, err)
	}
	kept = true
	return nil
}

// bodyReader reads an answer's body: it calls onData whenever a read brings
// data and keeps the error a read failed with, so that it is told from one of
// the file written.
type bodyReader struct {
	r      io.Reader
	onData func()
	err    error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		b.onData()
	}
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}
