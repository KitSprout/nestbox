package ipc

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// What one run printed is told from what the runs before and after it did.
func TestTheOutputOfARunEndsWhereTheNextBegins(t *testing.T) {
	out := Message{Type: TypeOutput, Stdout: []byte("one two three "), Stderr: []byte("ERR"),
		Runs: []OutputRun{{PID: 1}, {PID: 2, Stdout: 4}, {PID: 3, Stdout: 8, Stderr: 3}}}
	for pid, want := range map[int]string{1: "one \n", 2: "two \nERR", 3: "three \n", 4: ""} {
		if got := string(RunOutput(out, pid)); got != want {
			t.Errorf("run %d: %q, want %q", pid, got, want)
		}
	}
}

func TestFramesCarryALengthAndJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, map[string]int{"a": 1}); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	if n := binary.BigEndian.Uint32(raw[:4]); int(n) != len(raw)-4 || string(raw[4:]) != `{"a":1}` {
		t.Fatalf("frame %q", raw)
	}
	body, err := ReadFrame(&buf)
	if err != nil || string(body) != `{"a":1}` {
		t.Fatalf("ReadFrame = %q, %v", body, err)
	}
	if _, err := ReadFrame(&buf); !errors.Is(err, io.EOF) {
		t.Fatalf("at the end: %v, want EOF", err)
	}
}

func TestOversizedAndTruncatedFramesAreRefused(t *testing.T) {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], MaxFrame+1)
	if _, err := ReadFrame(bytes.NewReader(hdr[:])); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized: %v", err)
	}
	binary.BigEndian.PutUint32(hdr[:], 10)
	if _, err := ReadFrame(bytes.NewReader(append(hdr[:], 'x'))); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("truncated: %v", err)
	}
	if err := WriteFrame(io.Discard, strings.Repeat("x", MaxFrame)); err == nil {
		t.Fatal("an oversized message was written")
	}
}

func TestMessageEnvelopeAndRoundTrip(t *testing.T) {
	exit := 1
	at := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	spec := LaunchSpec{Service: Folder("web"), Exe: "/x/claude", Args: []string{"remote-control"}, Cwd: "/srv/web",
		Env: []string{"A=1"}, TTY: true, Restart: DefaultRestart(), StopGrace: Duration(StopGrace)}
	in := []Message{
		{Type: TypeHello, ID: "1", Program: "keeper", Version: "1.2.0", Versions: []int{1},
			KnownGoodWarden: "1.1.0", KeeperTrial: &KeeperTrial{Version: "1.2.0", Attempts: 1}},
		{Type: TypeSetState, ID: "2", CID: "01JCID", Specs: []LaunchSpec{spec.WithID()}, Disabled: []Service{Extension("old")},
			Holds: []Hold{{Service: Folder("web"), Module: "login", Reason: "login_invalid"}}},
		{Type: TypeStop, ID: "3", Service: Folder("web"), Mode: StopGraceful},
		{Type: TypeLogDebug, ID: "4", Debug: []DebugSelector{{Selector: "folder:web", Until: at}}},
		{Type: TypeUpgradeWarden, ID: "5", Version: "1.3.0", Exe: "/d/versions/nestbox/1.3.0/nestbox"},
		{Type: TypeServiceState, Proc: &ServiceProc{Service: Folder("web"), State: StateExited, PID: 42, ExitCode: &exit}},
		{Type: TypePendingRecords, Records: []Record{{At: at, Kind: RecordWardenFileRefused, Detail: "mode 0777"}}},
		{Type: TypeAck, ID: "3", OK: true},
		{Type: TypeAck, ID: "9", Code: CodeUnknownService, Error: "unknown service"},
		{Type: TypeOutput, ID: "6", Service: Folder("web"), Stdout: []byte("out"), Runs: []OutputRun{{PID: 42, Stdout: 0}}},
	}
	var buf bytes.Buffer
	for _, m := range in {
		if err := WriteMessage(&buf, m); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range in {
		got, err := ReadMessage(&buf)
		if err != nil {
			t.Fatal(err)
		}
		want.V = ProtocolVersion
		wb, _ := json.Marshal(want)
		gb, _ := json.Marshal(got)
		if !bytes.Equal(wb, gb) {
			t.Errorf("message %d:\n got %s\nwant %s", i, gb, wb)
		}
	}
}

func TestEveryMessageCarriesVersionTypeAndID(t *testing.T) {
	b, err := Encode(Message{Type: TypeHealth, ID: "7", CID: "c"})
	if err != nil {
		t.Fatal(err)
	}
	var env map[string]any
	_ = json.Unmarshal(b, &env)
	if env["v"] != float64(ProtocolVersion) || env["type"] != "health" || env["id"] != "7" || env["cid"] != "c" {
		t.Fatalf("envelope %s", b)
	}
	if _, err := Encode(Message{ID: "x"}); err == nil {
		t.Fatal("a message without a type was encoded")
	}
}

func TestUnknownFieldsAndTypesAreIgnored(t *testing.T) {
	m, err := Decode([]byte(`{"v":1,"type":"shiny_new","id":"8","added_later":{"x":1},"kind":"shiny","name":"web"}`))
	if err != nil {
		t.Fatalf("Decode = %v", err)
	}
	if m.Type != "shiny_new" || m.Service != (Service{Kind: "shiny", Name: "web"}) || m.ID != "8" {
		t.Fatalf("decoded %+v", m)
	}
	if Known(m.Type) || !Known(TypeSetState) {
		t.Fatal("Known misjudges message types")
	}
	if _, err := Decode([]byte(`{"v":1}`)); err == nil {
		t.Fatal("a message without a type was accepted")
	}
	if _, err := Decode([]byte(`not json`)); err == nil {
		t.Fatal("non-JSON was accepted")
	}
}

func TestSpecIDLeavesOutTheStartDelay(t *testing.T) {
	a := LaunchSpec{Service: Folder("web"), Exe: "/x", Args: []string{"a"}, Restart: DefaultRestart()}
	b := a
	b.StartDelay = Duration(4 * time.Second)
	b.SpecID = "stale"
	if a.ComputeID() != b.ComputeID() {
		t.Fatal("start delay or an old id changed the spec id")
	}
	c := a
	c.Args = []string{"b"}
	if a.ComputeID() == c.ComputeID() {
		t.Fatal("different arguments gave the same spec id")
	}
	if a.WithID().SpecID != a.ComputeID() || len(a.ComputeID()) != 64 {
		t.Fatalf("WithID = %q", a.WithID().SpecID)
	}
}

func TestKeeperRestartBackoff(t *testing.T) {
	r := DefaultRestart()
	want := []time.Duration{0, 10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute,
		5 * time.Minute, 5 * time.Minute}
	for n, w := range want {
		if got := r.DelayFor(n); got != w {
			t.Errorf("DelayFor(%d) = %v, want %v", n, got, w)
		}
	}
	if r.DelayFor(-1) != 0 || (RestartPolicy{}).DelayFor(3) != 0 {
		t.Error("out-of-range restart numbers are not handled")
	}
	if time.Duration(r.StableAfter) != 10*time.Minute {
		t.Errorf("StableAfter = %v, want 10m", time.Duration(r.StableAfter))
	}
	if StopGrace != 30*time.Second || ExitStartRefused != -1 {
		t.Errorf("StopGrace %v, ExitStartRefused %d", StopGrace, ExitStartRefused)
	}
}

func TestDurationsAreWrittenAsText(t *testing.T) {
	b, _ := json.Marshal(Duration(90 * time.Second))
	if string(b) != `"1m30s"` {
		t.Fatalf("marshal %s", b)
	}
	var d Duration
	if err := json.Unmarshal([]byte(`"2s"`), &d); err != nil || time.Duration(d) != 2*time.Second {
		t.Fatalf("unmarshal %v %v", d, err)
	}
	if err := json.Unmarshal([]byte(`"soon"`), &d); err == nil {
		t.Fatal("a bad duration was accepted")
	}
	if err := json.Unmarshal([]byte(`5`), &d); err == nil {
		t.Fatal("a number was accepted as a duration")
	}
}
