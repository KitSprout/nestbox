package netprobe

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// testCert is a self-signed certificate for api.anthropic.com and 127.0.0.1,
// trusted only by the pool the tests hand the prober.
func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "nestbox probe test"},
		DNSNames:     []string{"api.anthropic.com"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:         true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

// tlsService accepts TLS connections, completes the handshake and records
// whether the client then sent any application data before closing.
type tlsServer struct {
	ln                    net.Listener
	mu                    sync.Mutex
	handshakes, dataConns int
	done                  chan struct{}
}

func startTLSServer(t *testing.T, cert tls.Certificate) *tlsServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &tlsServer{ln: ln, done: make(chan struct{}, 16)}
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				tc := tls.Server(c, cfg)
				if err := tc.Handshake(); err != nil {
					s.done <- struct{}{}
					return
				}
				buf := make([]byte, 1)
				_, err := tc.Read(buf)
				s.mu.Lock()
				s.handshakes++
				if err == nil {
					s.dataConns++
				}
				s.mu.Unlock()
				s.done <- struct{}{}
			}()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return s
}

func (s *tlsServer) wait(t *testing.T) (handshakes, dataConns int) {
	t.Helper()
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handshakes, s.dataConns
}

// connectProxy is a minimal HTTP proxy that answers CONNECT by tunnelling to
// target, whatever host the client named, and records what it was asked.
type connectProxy struct {
	ln     net.Listener
	mu     sync.Mutex
	asked  []string
	auth   []string
	refuse bool
}

func startProxy(t *testing.T, target string, refuse bool) *connectProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &connectProxy{ln: ln, refuse: refuse}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c, target)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return p
}

func (p *connectProxy) serve(c net.Conn, target string) {
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	p.mu.Lock()
	p.asked = append(p.asked, req.Method+" "+req.Host)
	p.auth = append(p.auth, req.Header.Get("Proxy-Authorization"))
	p.mu.Unlock()
	if req.Method != http.MethodConnect || p.refuse {
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	up, err := net.Dial("tcp", target)
	if err != nil {
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	defer up.Close()
	_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
	go func() { _, _ = io.Copy(up, br); up.(*net.TCPConn).CloseWrite() }()
	_, _ = io.Copy(c, up)
}

func (p *connectProxy) requests() ([]string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.asked...), append([]string(nil), p.auth...)
}

func TestTheProbeCompletesAHandshakeAndSendsNoData(t *testing.T) {
	cert, pool := testCert(t)
	srv := startTLSServer(t, cert)
	pr := TLSProber{Addr: srv.ln.Addr().String(), TLS: &tls.Config{RootCAs: pool}}
	if err := pr.Probe(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if hs, data := srv.wait(t); hs != 1 || data != 0 {
		t.Fatalf("handshakes %d, connections with data %d", hs, data)
	}
}

// The service's HTTPS_PROXY is used the way the service uses it: CONNECT to
// api.anthropic.com:443 through the proxy, then the TLS handshake inside.
func TestTheProbeGoesThroughTheServicesProxy(t *testing.T) {
	cert, pool := testCert(t)
	srv := startTLSServer(t, cert)
	px := startProxy(t, srv.ln.Addr().String(), false)
	pr := TLSProber{TLS: &tls.Config{RootCAs: pool}} // default address api.anthropic.com:443
	if err := pr.Probe(context.Background(), "http://user:secret@"+px.ln.Addr().String()); err != nil {
		t.Fatal(err)
	}
	if hs, data := srv.wait(t); hs != 1 || data != 0 {
		t.Fatalf("handshakes %d, connections with data %d", hs, data)
	}
	asked, auth := px.requests()
	if len(asked) != 1 || asked[0] != "CONNECT api.anthropic.com:443" {
		t.Fatalf("proxy was asked %q", asked)
	}
	if want := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:secret")); auth[0] != want {
		t.Fatalf("proxy authorization %q, want %q", auth[0], want)
	}
	// A proxy given without a scheme, as people write HTTPS_PROXY, works too.
	if err := pr.Probe(context.Background(), px.ln.Addr().String()); err != nil {
		t.Fatal(err)
	}
}

func TestTheProbeReportsEachKindOfFailure(t *testing.T) {
	cert, pool := testCert(t)
	srv := startTLSServer(t, cert)

	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closed.Addr().String()
	closed.Close()

	silent, err := net.Listen("tcp", "127.0.0.1:0") // accepts, never answers
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		var held []net.Conn
		defer func() {
			for _, c := range held {
				c.Close()
			}
		}()
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			held = append(held, c)
		}
	}()

	refusing := startProxy(t, srv.ln.Addr().String(), true)
	cases := []struct {
		name, addr, proxy string
		cfg               *tls.Config
		want              string
	}{
		{"nothing listening", closedAddr, "", &tls.Config{RootCAs: pool}, "refused"},
		{"no handshake answer", silent.Addr().String(), "", &tls.Config{RootCAs: pool}, "timeout"},
		// An empty pool, not the system's: on Linux the system pool is read
		// from disk at its first use, which can take longer than this
		// probe's timeout on a loaded host.
		{"untrusted certificate", srv.ln.Addr().String(), "", &tls.Config{RootCAs: x509.NewCertPool()}, "certificate"},
		{"proxy refuses", "api.anthropic.com:443", "http://" + refusing.ln.Addr().String(), &tls.Config{RootCAs: pool}, "502"},
		{"proxy not listening", "api.anthropic.com:443", "http://" + closedAddr, &tls.Config{RootCAs: pool}, "refused"},
		{"unsupported proxy", "api.anthropic.com:443", "socks5://127.0.0.1:1080", &tls.Config{RootCAs: pool}, "socks5"},
	}
	for _, c := range cases {
		pr := TLSProber{Addr: c.addr, Timeout: 300 * time.Millisecond, TLS: c.cfg}
		err := pr.Probe(context.Background(), c.proxy)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want one mentioning %q", c.name, err, c.want)
		}
	}

	// A cancelled context stops the probe too.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = TLSProber{Addr: silent.Addr().String(), TLS: &tls.Config{RootCAs: pool}}.Probe(ctx, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}
