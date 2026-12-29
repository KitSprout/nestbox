package ipc

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// samples is one of each message, by the name of its file: the keeper is
// replaced rarely, so a warden meets keepers of earlier versions, and what they
// say to each other keeps its form.
func samples() map[string]Message {
	at := time.Date(2027, 3, 2, 14, 10, 7, 0, time.UTC)
	restart := RestartPolicy{Delays: []Duration{0, Duration(10 * time.Second)}, StableAfter: Duration(10 * time.Minute)}
	spec := func(svc Service, id, exe, dir string, tty bool, args ...string) LaunchSpec {
		return LaunchSpec{Service: svc, Exe: exe, Args: args, Cwd: dir, Env: []string{"HOME=/home/you"}, TTY: tty, Restart: restart,
			StopGrace: Duration(30 * time.Second), StartDelay: Duration(2 * time.Second), SpecID: id}
	}
	specs := []LaunchSpec{
		spec(Folder("entry"), "1f0e", "/home/you/claude", "/home/you/nestbox-entry", true, "remote-control"),
		spec(Folder("notes"), "2a7c", "/home/you/claude", "/home/you/notes", true, "remote-control"),
		spec(Extension("notes"), "3b91", "/home/you/bin/notes", "/home/you/data", false, "serve"),
	}
	withChannel := spec(Extension("lamp"), "4c02", "/home/you/bin/lamp", "/home/you/lamp", false, "serve")
	withChannel.Channel = ChannelStdio
	code, trialTime, size, claudeOK := 1, Duration(10*time.Minute), int64(5<<20), true
	running := ServiceProc{Service: Folder("notes"), State: StateRunning, PID: 822, PGID: 822, Start: at, Run: "0b7e6c1e-52a4-4f0a-9a53-6c1f7c1c9a44:2714", Since: at, SpecID: "2a7c"}
	exited := ServiceProc{Service: Extension("notes"), State: StateExited, ExitCode: &code, Restarts: 2, Since: at, SpecID: "3b91"}
	stopped := ServiceProc{Service: Folder("entry"), State: StateStopped, Signal: "interrupt", Since: at, SpecID: "1f0e", Asked: true}
	noted := exited
	noted.PID, noted.PGID, noted.Start, noted.Run = 823, 823, at, "0b7e6c1e-52a4-4f0a-9a53-6c1f7c1c9a44:2915"
	asked := ServiceProc{Service: Folder("entry"), State: StateExited, PID: 821, PGID: 821, Start: at, Signal: "interrupt", Since: at, SpecID: "1f0e", Asked: true}
	trial := &KeeperTrial{Version: "0.5.1", Attempts: 2, Failures: 1, Stable: false, Ends: at}
	return map[string]Message{
		"hello-keeper": {Type: TypeHello, Program: "keeper", Version: "0.5.0", Versions: []int{2}, KnownGoodWarden: "0.5.0", KeeperTrial: trial,
			WardenTrialEnds: at, Specs: specs, Services: []ServiceProc{stopped, exited, running}},
		"hello-warden": {Type: TypeHello, ID: "w1", Program: "warden", Version: "0.5.0", Versions: []int{2}},
		"set_state": {Type: TypeSetState, ID: "w2", CID: "01JCID", Specs: specs, Disabled: []Service{Extension("notes")},
			Holds: []Hold{{Service: Folder("notes"), Module: "login", Reason: "login_invalid"}}},
		"start":      {Type: TypeStart, ID: "w3", Service: Folder("notes")},
		"stop":       {Type: TypeStop, ID: "w4", Service: Extension("notes"), Mode: StopGraceful},
		"restart":    {Type: TypeRestart, ID: "w5", Service: Folder("entry"), Mode: StopNow},
		"get_output": {Type: TypeGetOutput, ID: "w6", Service: Extension("notes")},
		"health":     {Type: TypeHealth, ID: "w7"},
		"log_debug": {Type: TypeLogDebug, ID: "w8", Debug: []DebugSelector{{Selector: "folder:notes", Until: at}, {Selector: "keeper"}},
			LogFileBytes: &size},
		"upgrade_warden": {Type: TypeUpgradeWarden, ID: "w9", Version: "0.5.1", Exe: "/data/versions/nestbox/0.5.1/nestbox", Retry: true, TrialTime: &trialTime},
		"upgrade_keeper": {Type: TypeUpgradeKeeper, ID: "w10", Version: "0.5.1", Exe: "/data/versions/nestbox/0.5.1/nestbox", Retry: true, TrialTime: &trialTime},
		"warden_ending":  {Type: TypeWardenEnding, ID: "w11"},
		"switch":         {Type: TypeSwitch, ID: "w12", CID: "sw-1", Journal: "/data/state/switch.json"},
		"switch_canary":  {Type: TypeSwitchCanary, ID: "w13", Canary: &SwitchCanary{Folder: "notes", OK: false, ClaudeOK: &claudeOK, Reason: "not_online"}},
		"switch_proceed": {Type: TypeSwitchProceed, ID: "w16", SwitchID: "sw-20270302T141007Z-0.5.1"},
		"switch_state": {Type: TypeSwitchState, CID: "sw-1", Switch: &SwitchState{To: "0.5.1", Stage: "trial", Since: at, Attempts: 1, EndsAt: at,
			Result: &SwitchResult{Outcome: "returned", Stage: "trial", Code: "start_failed", Detail: "no hello", At: at}}},
		"service_state":         {Type: TypeServiceState, Proc: &running},
		"service_state-exited":  {Type: TypeServiceState, Proc: &exited},
		"service_state-stopped": {Type: TypeServiceState, Proc: &stopped},
		"health_reply": {Type: TypeHealthReply, ID: "w7", Version: "0.5.0", KnownGoodWarden: "0.5.0", KeeperTrial: trial, WardenTrialEnds: at,
			Services: []ServiceProc{running, exited}},
		"pending_records": {Type: TypePendingRecords, Records: []Record{
			{At: at, Kind: RecordServiceExited, Service: &exited.Service, Detail: "notes exit 1", Proc: &noted, Earlier: true},
			{At: at, Kind: RecordServiceExited, Service: &asked.Service, Detail: "entry signal interrupt", Proc: &asked},
			{At: at, Kind: RecordRolledBack, Version: "0.5.1", Detail: "warden"},
			{At: at, Kind: RecordWardenFileRefused, Detail: "writable"}}},
		"set_state-channel":      {Type: TypeSetState, ID: "w14", Specs: []LaunchSpec{withChannel}},
		"channel_in":             {Type: TypeChannelIn, ID: "w15", Service: Extension("lamp"), PID: 824, Line: `{"type":"hello","id":"h-1"}`},
		"channel_out":            {Type: TypeChannelOut, Service: Extension("lamp"), PID: 824, Line: `{"type":"hello","id":"h-1"}`},
		"channel_out-too_long":   {Type: TypeChannelOut, Service: Extension("lamp"), PID: 824, Line: `{"type":"send","text":"on and on`, Cut: CutTooLong},
		"channel_out-unfinished": {Type: TypeChannelOut, Service: Extension("lamp"), PID: 824, Line: `{"type":"se`, Cut: CutUnfinished},
		"channel_out-lost":       {Type: TypeChannelOut, Service: Extension("lamp"), PID: 824, Lost: 12},
		"pending_records-channel": {Type: TypePendingRecords, Records: []Record{
			{At: at, Kind: RecordChannelLost, Service: &withChannel.Service, Detail: "3 lines"}}},
		"ack":         {Type: TypeAck, ID: "w3", OK: true},
		"ack-refused": {Type: TypeAck, ID: "w4", Code: CodeUnknownService, Error: "unknown service: extension notes"},
		"output": {Type: TypeOutput, ID: "w6", Service: Extension("notes"), Stdout: []byte("one\ntwo\n"), Stderr: []byte("late\n"),
			Runs: []OutputRun{{PID: 820, Start: at, Stdout: 0, Stderr: 0, Cut: true}, {PID: 823, Start: at, Stdout: 4, Stderr: 0}}},
	}
}

// Each message is written as its sample in testdata/messages, and the sample is
// read back whole. A sample is changed by what is added to the protocol and by
// nothing else; a new one is written with NESTBOX_WRITE_SAMPLES=1.
func TestTheMessagesKeepTheirForm(t *testing.T) {
	t.Parallel()
	have := samples()
	dir := filepath.Join("testdata", "messages")
	types, paths := map[string]bool{}, map[string]bool{}
	for name, m := range have {
		types[m.Type] = true
		b, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		var got bytes.Buffer
		if err := json.Indent(&got, b, "", "  "); err != nil {
			t.Fatal(err)
		}
		got.WriteByte('\n')
		file := filepath.Join(dir, name+".json")
		if os.Getenv("NESTBOX_WRITE_SAMPLES") == "1" {
			if err := os.WriteFile(file, got.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(got.Bytes(), want) {
			t.Errorf("%s: %v; the message is written as\n%s", file, err, got.Bytes())
			continue
		}
		back, err := Decode(want)
		m.V = ProtocolVersion
		if err != nil || !reflect.DeepEqual(back, m) {
			t.Errorf("%s is read as %+v, %v; want %+v", name, back, err, m)
		}
		var v any
		_ = json.Unmarshal(want, &v)
		pathsOf(v, "", paths)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if _, ok := have[strings.TrimSuffix(f.Name(), ".json")]; !ok {
			t.Errorf("%s is no message's sample any more", f.Name())
		}
	}
	for typ := range knownTypes {
		if !types[typ] {
			t.Errorf("no sample of the message %s", typ)
		}
	}
	for _, p := range fieldsOf(reflect.TypeFor[Message](), "") {
		if !paths[p] {
			t.Errorf("no sample has the field %s", p)
		}
	}
}

// pathsOf notes the path of every field in v.
func pathsOf(v any, at string, into map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			into[at+"."+k] = true
			pathsOf(e, at+"."+k, into)
		}
	case []any:
		for _, e := range x {
			pathsOf(e, at, into)
		}
	}
}

// fieldsOf are the paths of the fields that the type is written with.
func fieldsOf(t reflect.Type, at string) (out []string) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || t == reflect.TypeFor[time.Time]() {
		return nil
	}
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" {
			out = append(out, fieldsOf(f.Type, at)...)
			continue
		}
		out = append(append(out, at+"."+name), fieldsOf(f.Type, at+"."+name)...)
	}
	return out
}

// Every code that a request can be refused with is declared once.
func TestARefusalHasADeclaredCode(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("refusals.go")
	if err != nil {
		t.Fatal(err)
	}
	var written []string
	for l := range strings.Lines(string(b)) {
		if name, rest, ok := strings.Cut(l, "= \""); ok && strings.HasPrefix(strings.TrimSpace(name), "Code") {
			code, _, _ := strings.Cut(rest, "\"")
			written = append(written, code)
		}
	}
	slices.Sort(written)
	if declared := slices.Sorted(maps.Keys(refusals)); len(written) == 0 || !slices.Equal(written, declared) {
		t.Errorf("the constants are %q, the list has %q", written, declared)
	}
	if Refusal("") || Refusal("unknown service: folder web") {
		t.Error("a text passes for a code")
	}
}

// The ids of specs without a channel are those of before there was one: a
// changed id would restart every service of a host.
func TestASpecWithoutAChannelKeepsItsID(t *testing.T) {
	t.Parallel()
	want := []string{"d0a742bbc26b53117feb1d186a85e2c7b8e2d3d9c234b181759c07171db1de53",
		"eae62d3ff3cf94b6d69afa7761a10fdb91e4cd8a1946f94b549e91b170de6571",
		"c9b664d79285bba5136b423c420da72fa715fd83a23e3df57ce2300aec26d9e3"}
	for i, s := range samples()["set_state"].Specs {
		if got := s.ComputeID(); got != want[i] {
			t.Errorf("%s %s has the id %s, want %s", s.Kind, s.Name, got, want[i])
		}
		with := s
		with.Channel = ChannelStdio
		if with.ComputeID() == want[i] {
			t.Errorf("%s %s has the same id with a channel", s.Kind, s.Name)
		}
	}
}

// The longest line fits into one message, whatever its bytes are written as.
func TestTheLongestLineFitsIntoAMessage(t *testing.T) {
	t.Parallel()
	for _, b := range []string{"a", "\x01", "<", "\xff"} {
		var buf bytes.Buffer
		if err := WriteMessage(&buf, Message{Type: TypeChannelOut, Service: Extension("lamp"), PID: 1 << 22, Line: strings.Repeat(b, ExtLineMax)}); err != nil {
			t.Errorf("a line of %q: %v", b, err)
		}
	}
}
