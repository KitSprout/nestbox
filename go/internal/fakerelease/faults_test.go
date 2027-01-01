package fakerelease_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/download"
	"nestbox/internal/fakerelease"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/releases"
)

var exe = bytes.Repeat([]byte("0123456789abcdef"), 512)

// front is an HTTPS server before a stand-in site: fault, when set, answers the
// requests for path in the site's place, n counting them from 1. It says false
// to have the site answer.
type front struct {
	*httptest.Server
	plain *httptest.Server // the same site over plain http
	path  string
	fault func(w http.ResponseWriter, r *http.Request, n int) bool

	mu   sync.Mutex
	hits int
}

func newFront(t *testing.T, site http.Handler) *front {
	f := &front{plain: httptest.NewServer(site)}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == f.path {
			f.mu.Lock()
			f.hits++
			n := f.hits
			f.mu.Unlock()
			if f.fault != nil && f.fault(w, r, n) {
				return
			}
		}
		site.ServeHTTP(w, r)
	}))
	t.Cleanup(f.plain.Close)
	t.Cleanup(f.Close)
	return f
}

// fullDisk is a new file on a disk that gets full while it is written.
type fullDisk struct{ *os.File }

func (f fullDisk) Write(p []byte) (int, error) {
	n, _ := f.File.Write(p[:len(p)/2])
	return n, &fs.PathError{Op: "write", Path: f.Name(), Err: syscall.ENOSPC}
}

func createFull(path string) (download.NewFile, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	return fullDisk{f}, err
}

// under is one of the two sources of releases behind a front.
type under struct {
	f             *front
	clk           *clocktest.Fake
	folder        string // where an executable is written
	small, exe    string // the paths of a small file and of the executable
	smallCap      int
	getSmall, get func(ctx context.Context) error
	placed        string // the executable once it was fetched
	kind, code    func(err error) string
}

func claudeSource(t *testing.T, full bool) *under {
	site := fakerelease.NewClaude(t)
	site.SetChannel("latest", "2.1.400")
	site.AddVersion(t, "2.1.400", "linux-x64", exe)
	f := newFront(t, site.Server.Config.Handler)
	lay, err := layout.New(layout.MacOS, t.TempDir(), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	u := &under{f: f, clk: clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)), folder: lay.ClaudeVersions(),
		small: "/latest", exe: "/2.1.400/linux-x64/claude", smallCap: 1 << 10, placed: lay.ClaudeExe("2.1.400"), code: logx.CodeOf,
		kind: func(err error) string { return string(download.KindOf(err)) }}
	cfg := site.Config(t, lay, "linux-x64", u.clk, nil)
	cfg.BaseURL, cfg.HTTP, cfg.AllowHTTP = f.URL, f.Client(), false
	if full {
		cfg.Create = createFull
	}
	src, err := download.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	m, err := src.Manifest(context.Background(), "2.1.400")
	if err != nil {
		t.Fatal(err)
	}
	u.getSmall = func(ctx context.Context) error { _, err := src.Channel(ctx, "latest"); return err }
	u.get = func(ctx context.Context) error { _, err := src.Install(ctx, m); return err }
	return u
}

func nestboxSource(t *testing.T, full bool) *under {
	site := fakerelease.NewNestbox(t)
	site.Publish("1.1.0", exe)
	f := newFront(t, site.Server.Config.Handler)
	folder := t.TempDir()
	at := "/" + fakerelease.NestboxRepo + "/releases/download/v1.1.0/"
	u := &under{f: f, clk: clocktest.New(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)), folder: folder,
		small: at + "SHA256SUMS", exe: at + fakerelease.Asset(), smallCap: 64 << 10, placed: filepath.Join(folder, "nestbox"),
		kind: func(err error) string { return string(releases.KindOf(err)) },
		code: func(err error) string {
			var ref *releases.RefusedError
			if errors.As(err, &ref) {
				return ref.Reason
			}
			return logx.CodeOf(err)
		}}
	reach := download.ClientConfig{HTTP: f.Client(), Clock: u.clk}
	if full {
		reach.Create = createFull
	}
	client, err := download.NewClient(reach)
	if err != nil {
		t.Fatal(err)
	}
	src, err := releases.New(releases.Config{Repo: fakerelease.NestboxRepo, APIBase: f.URL, DownloadBase: f.URL,
		Keys: []ed25519.PublicKey{site.Pub}, Client: client})
	if err != nil {
		t.Fatal(err)
	}
	list, err := src.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c, err := src.Read(context.Background(), list[0])
	if err != nil {
		t.Fatal(err)
	}
	u.getSmall = func(ctx context.Context) error { _, err := src.Read(ctx, list[0]); return err }
	u.get = func(ctx context.Context) error { _, err := src.Fetch(ctx, c, u.placed); return err }
	return u
}

// both runs test against each source of releases.
func both(t *testing.T, full bool, test func(t *testing.T, u *under)) {
	for name, make := range map[string]func(*testing.T, bool) *under{"Claude Code": claudeSource, "nestbox": nestboxSource} {
		t.Run(name, func(t *testing.T) { test(t, make(t, full)) })
	}
}

// left are the files of a download in the folder of executables.
func (u *under) left(t *testing.T) []string {
	var out []string
	err := filepath.WalkDir(u.folder, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil && !strings.HasPrefix(d.Name(), ".") && path != u.folder {
			out = append(out, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type answer = func(w http.ResponseWriter, r *http.Request, n int) bool

func status(code int) answer {
	return func(w http.ResponseWriter, _ *http.Request, _ int) bool { w.WriteHeader(code); return true }
}

// redirects sends a request on to the same address n times before it is served.
func redirects(n int) answer {
	return func(w http.ResponseWriter, r *http.Request, _ int) bool {
		at, _ := strconv.Atoi(r.URL.Query().Get("at"))
		if at == n {
			return false
		}
		http.Redirect(w, r, fmt.Sprintf("%s?at=%d", r.URL.Path, at+1), http.StatusFound)
		return true
	}
}

// send serves body with this length announced, -1 for none.
func send(length int64, body []byte) answer {
	return func(w http.ResponseWriter, _ *http.Request, _ int) bool {
		if length >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		} else {
			w.(http.Flusher).Flush()
		}
		_, _ = w.Write(body)
		return true
	}
}

func first(a answer) answer {
	return func(w http.ResponseWriter, r *http.Request, n int) bool { return n == 1 && a(w, r, n) }
}

// TestEachFaultOfADownloadIsToldAsWhatItIs holds the two sources to one table:
// what a site or this host does wrong, what the failure is told as, and how
// often the file was asked for. "" as the kind: the file was taken.
func TestEachFaultOfADownloadIsToldAsWhatItIs(t *testing.T) {
	t.Parallel()
	const network, content, local = "network", "content", "local"
	other := bytes.Repeat([]byte("x"), len(exe))
	for _, c := range []struct {
		name       string
		fault      answer
		full       bool // the disk gets full
		kind, code string
		asked      int
		small      bool // the fault meets a small file too, with the same end
	}{
		{name: "none", asked: 1, small: true},
		{name: "ten redirects", fault: redirects(10), asked: 11, small: true},
		{name: "eleven redirects", fault: redirects(11), kind: network, code: "fetch_failed", asked: 11, small: true},
		{name: "not there", fault: status(http.StatusNotFound), kind: network, code: "fetch_failed", asked: 1, small: true},
		{name: "gone", fault: status(http.StatusGone), kind: network, code: "fetch_failed", asked: 1, small: true},
		{name: "too many requests", fault: status(http.StatusTooManyRequests), kind: network, code: "fetch_failed", asked: 1, small: true},
		{name: "a server error", fault: status(http.StatusBadGateway), kind: network, code: "fetch_failed", asked: 1, small: true},
		{name: "cut off", fault: send(int64(len(exe)), exe[:100]), kind: network, code: "fetch_failed", asked: 1, small: true},
		{name: "announced as too large", fault: send(1<<40, nil), kind: content, code: "hash_mismatch", asked: 2},
		{name: "shorter once", fault: first(send(-1, exe[:100])), asked: 2},
		{name: "shorter twice", fault: send(-1, exe[:100]), kind: content, code: "hash_mismatch", asked: 2},
		{name: "empty twice", fault: send(0, nil), kind: content, code: "hash_mismatch", asked: 2},
		{name: "other bytes once", fault: first(send(int64(len(other)), other)), asked: 2},
		{name: "other bytes twice", fault: send(int64(len(other)), other), kind: content, code: "hash_mismatch", asked: 2},
		{name: "a full disk", full: true, kind: local, code: "no_space", asked: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			both(t, c.full, func(t *testing.T, u *under) {
				u.f.path, u.f.fault = u.exe, c.fault
				err := u.get(context.Background())
				if u.kind(err) != c.kind || u.code(err) != c.code || u.f.hits != c.asked {
					t.Errorf("%v: %q, %q after %d requests; want %q, %q after %d", err, u.kind(err), u.code(err), u.f.hits, c.kind, c.code, c.asked)
				}
				if left := u.left(t); err != nil && len(left) != 0 {
					t.Errorf("left behind: %q", left)
				}
				if err == nil {
					b, rerr := os.ReadFile(u.placed)
					fi, _ := os.Stat(u.placed)
					if rerr != nil || !bytes.Equal(b, exe) || fi.Mode().Perm() != 0o755 {
						t.Errorf("%d bytes, %v, %v", len(b), fi, rerr)
					}
				}
				if c.full && (!errors.Is(err, syscall.ENOSPC) || !strings.Contains(err.Error(), "no space left on device")) {
					t.Errorf("a full disk is not named: %v", err)
				}
				if !c.small {
					return
				}
				u.f.path, u.f.hits = u.small, 0
				if err := u.getSmall(context.Background()); u.kind(err) != c.kind || u.code(err) != c.code || u.f.hits != c.asked {
					t.Errorf("a small file: %v: %q, %q after %d requests", err, u.kind(err), u.code(err), u.f.hits)
				}
			})
		})
	}
}

func TestASmallFileOverItsCapIsNotRead(t *testing.T) {
	t.Parallel()
	both(t, false, func(t *testing.T, u *under) {
		u.f.path, u.f.fault = u.small, send(-1, bytes.Repeat([]byte("1"), u.smallCap+1))
		if err := u.getSmall(context.Background()); u.kind(err) != "content" || u.f.hits != 1 || !strings.Contains(err.Error(), "larger than") {
			t.Errorf("%v: %q after %d requests", err, u.kind(err), u.f.hits)
		}
	})
}

// A site can be reached over HTTPS and lead away from it; the plain server
// behind it holds the right file, so one that followed would take it.
func TestNoDownloadLeavesHTTPS(t *testing.T) {
	t.Parallel()
	both(t, false, func(t *testing.T, u *under) {
		plain := make(chan string, 4)
		site := u.f.plain.Config.Handler
		u.f.plain.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			plain <- r.URL.Path
			site.ServeHTTP(w, r)
		})
		u.f.fault = func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Query().Get("at") == "" { // first to HTTPS, then away from it
				http.Redirect(w, r, r.URL.Path+"?at=1", http.StatusFound)
			} else {
				http.Redirect(w, r, u.f.plain.URL+r.URL.Path, http.StatusFound)
			}
			return true
		}
		for path, get := range map[string]func(context.Context) error{u.small: u.getSmall, u.exe: u.get} {
			u.f.path = path
			if err := get(context.Background()); u.kind(err) != "network" || !strings.Contains(err.Error(), "not an https address") {
				t.Errorf("%s: %v", path, err)
			}
		}
		if len(plain) != 0 || len(u.left(t)) != 0 {
			t.Errorf("%d requests over plain http, left %q", len(plain), u.left(t))
		}
	})
}

func TestAPlainHTTPSiteIsRefused(t *testing.T) {
	t.Parallel()
	site := fakerelease.NewNestbox(t)
	site.Publish("1.0.0", exe)
	client, err := download.NewClient(download.ClientConfig{Clock: clock.Real()})
	if err != nil {
		t.Fatal(err)
	}
	src, err := releases.New(releases.Config{Repo: fakerelease.NestboxRepo, APIBase: site.URL, DownloadBase: site.URL,
		Keys: []ed25519.PublicKey{site.Pub}, Client: client})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.List(context.Background()); err == nil || !strings.Contains(err.Error(), "not an https address") {
		t.Errorf("nestbox's: %v", err)
	}
	cs := fakerelease.NewClaude(t)
	cs.SetChannel("latest", "2.1.400")
	cfg := cs.Config(t, layout.Layout{Data: t.TempDir()}, "linux-x64", clock.Real(), nil)
	cfg.AllowHTTP = false
	csrc, err := download.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := csrc.Channel(context.Background(), "latest"); err == nil || !strings.Contains(err.Error(), "not an https address") {
		t.Errorf("Claude Code's: %v", err)
	}
}

// silent answers with the first n bytes of an executable, none and no header
// for -1, then nothing until the request ends; the connection ends without an answer,
// since one that is sent as the limit passes can still arrive.
func silent(n int) answer {
	return func(w http.ResponseWriter, r *http.Request, _ int) bool {
		if n >= 0 {
			w.Header().Set("Content-Length", strconv.Itoa(len(exe)))
			_, _ = w.Write(exe[:n])
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
		panic(http.ErrAbortHandler)
	}
}

func TestADownloadThatGoesSilentEndsAtItsLimitAndACancelEndsItAtOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		sent  int
		small bool
		limit time.Duration
	}{
		{"no answer", -1, false, time.Minute},
		{"an answer without a byte", 0, false, time.Minute},
		{"silent in the middle", 100, false, 2 * time.Minute},
		{"a small file without an answer", -1, true, time.Minute},
		{"a small file silent in the middle", 100, true, time.Minute},
	} {
		for _, cancelled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, cancelled %v", c.name, cancelled), func(t *testing.T) {
				t.Parallel()
				both(t, false, func(t *testing.T, u *under) {
					get := u.get
					u.f.path = u.exe
					if c.small {
						get, u.f.path = u.getSmall, u.small
					}
					asked := make(chan struct{}, 2)
					u.f.fault = func(w http.ResponseWriter, r *http.Request, n int) bool {
						asked <- struct{}{}
						return silent(c.sent)(w, r, n)
					}
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					ended := make(chan error, 1)
					start := u.clk.Now()
					go func() { ended <- get(ctx) }()
					clocktest.Receive(t, "the request", asked)
					// The limit in force once what was sent has been read.
					u.limitAt(t, start.Add(c.limit))
					if cancelled {
						cancel()
					} else {
						u.clk.Advance(c.limit)
					}
					err := clocktest.Receive(t, "the end of the download", ended)
					if u.kind(err) != "network" || errors.Is(err, context.Canceled) != cancelled || u.f.hits != 1 || len(u.left(t)) != 0 {
						t.Errorf("%v: %q after %d requests, left %q", err, u.kind(err), u.f.hits, u.left(t))
					}
				})
			})
		}
	}
}

// limitAt waits until the limit in force ends at at.
func (u *under) limitAt(t *testing.T, at time.Time) {
	t.Helper()
	for range 10_000 {
		if next, ok := u.clk.Next(); ok && next.Equal(at) {
			return
		}
		if err := clock.Sleep(t.Context(), clock.Real(), time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("no limit ends at %s", at)
}

// The limit is for the time without data, not for the whole download.
func TestASlowDownloadThatGoesOnIsNotAbandoned(t *testing.T) {
	t.Parallel()
	both(t, false, func(t *testing.T, u *under) {
		const pieces = 4
		next := make(chan struct{}, pieces) // it ends early only with an error, which ended tells
		u.f.path = u.exe
		u.f.fault = func(w http.ResponseWriter, r *http.Request, _ int) bool {
			w.Header().Set("Content-Length", strconv.Itoa(len(exe)))
			for i := range pieces {
				if i > 0 {
					select {
					case <-next:
					case <-r.Context().Done():
						return true
					}
				}
				_, _ = w.Write(exe[i*len(exe)/pieces : (i+1)*len(exe)/pieces])
				w.(http.Flusher).Flush()
			}
			return true
		}
		ended := make(chan error, 1)
		go func() { ended <- u.get(t.Context()) }()
		for range pieces - 1 {
			u.limitAt(t, u.clk.Now().Add(2*time.Minute))
			u.clk.Advance(100 * time.Second)
			next <- struct{}{}
		}
		if err := clocktest.Receive(t, "the end of the download", ended); err != nil || u.f.hits != 1 {
			t.Errorf("%v after %d requests", err, u.f.hits)
		}
	})
}

// proxyEnv has the test below, run as a program of its own, read both sites:
// the proxy variables are read once in each process.
const proxyEnv = "FAKERELEASE_BY_PROXY"

func TestBothSourcesGoByTheProxyOfTheEnvironment(t *testing.T) {
	if os.Getenv(proxyEnv) != "" {
		client, err := download.NewClient(download.ClientConfig{Clock: clock.Real()})
		if err != nil {
			t.Fatal(err)
		}
		src, err := releases.New(releases.Config{APIBase: "https://nestbox.invalid", Client: client})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = src.List(context.Background())
		csrc, err := download.New(download.Config{BaseURL: "https://claude.invalid", Platform: "linux-x64",
			Layout: layout.Layout{Data: t.TempDir()}, Clock: clock.Real()})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = csrc.Channel(context.Background(), "latest")
		return
	}
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var asked []string
	proxy := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.Host)
		mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
	})}
	go func() { _ = proxy.Serve(l) }()
	defer proxy.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestBothSourcesGoByTheProxyOfTheEnvironment$")
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(v), "=")
		return name == "NO_PROXY" || name == "HTTPS_PROXY" || name == "HTTP_PROXY"
	}), proxyEnv+"=1", "HTTPS_PROXY=http://"+l.Addr().String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(asked, []string{"CONNECT nestbox.invalid:443", "CONNECT claude.invalid:443"}) {
		t.Errorf("the proxy was asked for %q", asked)
	}
}
