package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type statusArgs struct {
	Folder string `json:"folder"`
}

func TestRequestEnvelope(t *testing.T) {
	req, err := NewRequest("status", "01JCID", statusArgs{Folder: "web"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(req)
	var env map[string]any
	_ = json.Unmarshal(b, &env)
	if env["v"] != float64(Version) || env["op"] != "status" || env["cid"] != "01JCID" {
		t.Fatalf("envelope %s", b)
	}
	if _, ok := env["pv"]; ok {
		t.Fatalf("a terminal request carries a plugin protocol version: %s", b)
	}
	var args statusArgs
	if err := req.DecodeArgs(&args); err != nil || args.Folder != "web" {
		t.Fatalf("args %+v %v", args, err)
	}
	plain, _ := NewRequest("time", "c", nil)
	if plain.Args != nil || plain.DecodeArgs(&args) != nil {
		t.Fatal("a request without arguments")
	}
	if _, err := NewRequest("", "c", nil); err == nil {
		t.Fatal("a request without an operation was made")
	}
}

func TestPluginRequestsCarryTheirProtocol(t *testing.T) {
	req, _ := NewPluginRequest("hook_signal", "c", map[string]string{"event": "Stop"})
	if req.PV != PluginProtocol {
		t.Fatalf("pv %d", req.PV)
	}
}

func TestRequestVersionCheck(t *testing.T) {
	if e := CheckVersion(Version); e != nil {
		t.Fatalf("current version refused: %v", e)
	}
	e := CheckVersion(Version + 1)
	if e == nil || e.Code != CodeVersion || !strings.Contains(e.Message, "newer") {
		t.Fatalf("newer version: %+v", e)
	}
	if CheckVersion(0) == nil {
		t.Fatal("a request without a version was accepted")
	}
}

func TestPluginProtocolsServedAreTheCurrentAndTwoBefore(t *testing.T) {
	cur := PluginProtocol
	for pv := cur - pluginProtocolsBack; pv <= cur; pv++ {
		if pv < pluginProtocolOldest {
			continue
		}
		if e := CheckPluginAgainst(PluginProtocol, pv); e != nil {
			t.Errorf("pv %d refused: %v", pv, e)
		}
	}
	old := CheckPluginAgainst(5, 2)
	if old == nil || old.Code != CodePluginProtocol || !strings.Contains(old.Message, "restart") {
		t.Fatalf("an older plugin: %+v", old)
	}
	if e := CheckPluginAgainst(5, 3); e != nil {
		t.Fatalf("two protocols back refused: %v", e)
	}
	former := CheckPluginAgainst(PluginProtocol, 1)
	if former == nil || former.Code != CodePluginProtocol || !strings.Contains(former.Message, "until the session starts again") {
		t.Fatalf("a plugin that knows the tools by their former names: %+v", former)
	}
	newer := CheckPluginAgainst(5, 6)
	if newer == nil || newer.Code != CodePluginProtocol || !strings.Contains(newer.Message, "newer") {
		t.Fatalf("a newer plugin: %+v", newer)
	}
	if CheckPluginAgainst(PluginProtocol, 0) == nil {
		t.Fatal("a plugin request without a protocol was accepted")
	}
}

func TestResponsesCarryDataOrAnError(t *testing.T) {
	ok, err := Reply(map[string]int{"n": 3})
	if err != nil || !ok.OK || ok.V != Version {
		t.Fatalf("reply %+v %v", ok, err)
	}
	var data map[string]int
	if err := ok.DecodeData(&data); err != nil || data["n"] != 3 {
		t.Fatalf("data %v %v", data, err)
	}
	bad := Fail(&Error{Code: CodeNotAllowed, Message: "Changes need a real terminal.", Where: "Run it in a terminal.", Exit: ExitNotAllowed})
	if bad.OK || bad.Error == nil || bad.Error.Exit != 3 {
		t.Fatalf("fail %+v", bad)
	}
	if err := bad.DecodeData(&data); err == nil || !strings.Contains(err.Error(), "real terminal") {
		t.Fatalf("decoding a failure: %v", err)
	}
	if got := bad.Error.Error(); got != "Changes need a real terminal. Run it in a terminal." {
		t.Fatalf("Error() = %q", got)
	}
}

func TestExitCodes(t *testing.T) {
	got := []int{ExitOK, ExitError, ExitUsage, ExitNotAllowed, ExitWardenDown, ExitNoClaude}
	for i, c := range got {
		if c != i {
			t.Fatalf("exit codes %v, want 0 to 5 in order", got)
		}
	}
}

func TestMessagesAreALengthAndJSON(t *testing.T) {
	var buf bytes.Buffer
	req, _ := NewRequest("status", "c", nil)
	if err := WriteMessage(&buf, req); err != nil {
		t.Fatal(err)
	}
	if n := binary.BigEndian.Uint32(buf.Bytes()[:4]); int(n) != buf.Len()-4 {
		t.Fatalf("length %d for %d bytes", n, buf.Len()-4)
	}
	var back Request
	if err := ReadMessage(&buf, &back); err != nil || back.Op != "status" {
		t.Fatalf("read %+v %v", back, err)
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], MaxMessage+1)
	if err := ReadMessage(bytes.NewReader(hdr[:]), &back); err == nil {
		t.Fatal("an oversized message was read")
	}
	buf.Reset()
	if err := WriteMessage(&buf, strings.Repeat("a", MaxMessage)); !errors.Is(err, ErrTooLarge) || buf.Len() != 0 {
		t.Fatalf("an oversized message: %v, %d bytes written", err, buf.Len())
	}
}

// pipeConn is a ReadWriter whose reads come from the answer and whose
// writes go to sent, or fail.
type pipeConn struct {
	answer   io.Reader
	sent     bytes.Buffer
	writeErr error
}

func (p *pipeConn) Read(b []byte) (int, error) { return p.answer.Read(b) }
func (p *pipeConn) Write(b []byte) (int, error) {
	if p.writeErr != nil {
		return 0, p.writeErr
	}
	return p.sent.Write(b)
}

func TestCallSendsOneRequestAndReadsOneResponse(t *testing.T) {
	var answer bytes.Buffer
	resp, _ := Reply("pong")
	_ = WriteMessage(&answer, resp)
	conn := &pipeConn{answer: &answer}
	req, _ := NewRequest("time", "c", nil)
	got, err := Call(conn, req)
	if err != nil || !got.OK {
		t.Fatalf("Call = %+v, %v", got, err)
	}
	var sent Request
	if err := ReadMessage(&conn.sent, &sent); err != nil || sent.Op != "time" {
		t.Fatalf("sent %+v %v", sent, err)
	}

	broken := &pipeConn{answer: &answer, writeErr: errors.New("broken pipe")}
	if _, err := Call(broken, req); !errors.Is(err, ErrNotSent) {
		t.Fatalf("a failed write: %v, want ErrNotSent", err)
	}
	if _, err := Call(&pipeConn{answer: &bytes.Buffer{}}, req); err == nil || errors.Is(err, ErrNotSent) {
		t.Fatalf("a lost reply: %v, want an error other than ErrNotSent", err)
	}
}

func TestDialReachesASocketAndCarriesACall(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nbdial")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var req Request
		if ReadMessage(c, &req) != nil {
			return
		}
		resp, _ := Reply(map[string]string{"op": req.Op})
		_ = WriteMessage(c, resp)
	}()
	conn, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req, _ := NewRequest("time", "c", nil)
	resp, err := Call(conn, req)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := resp.DecodeData(&got); err != nil || got["op"] != "time" {
		t.Fatalf("reply %+v %v", got, err)
	}
}

func TestDialSaysWhenNoWardenAnswers(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nbdial")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if _, err := Dial(context.Background(), filepath.Join(dir, "none.sock")); !errors.Is(err, ErrNoWarden) {
		t.Fatalf("no socket file: %v, want ErrNoWarden", err)
	}
	// A socket file nobody listens on, as a warden that died leaves it.
	stale := filepath.Join(dir, "stale.sock")
	ln, err := net.Listen("unix", stale)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	if _, err := Dial(context.Background(), stale); !errors.Is(err, ErrNoWarden) {
		t.Fatalf("a stale socket: %v, want ErrNoWarden", err)
	}
}
