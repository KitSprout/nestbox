package keeper

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/channel"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/proc"
)

// chanSpec is the spec of an extension's service with a channel.
func chanSpec(name, script string) ipc.LaunchSpec {
	sp := shSpec(name, script)
	sp.Service, sp.Channel = ipc.Extension(name), ipc.ChannelStdio
	return sp.WithID()
}

// waitLine waits for the next line of the service name and returns its message.
func (h *harness) waitLine(name string) ipc.Message {
	h.t.Helper()
	return h.waitFor("line of "+name, func(m ipc.Message) bool {
		return m.Type == ipc.TypeChannelOut && m.Service == ipc.Extension(name)
	})
}

func (h *harness) wantLine(name, want string) ipc.Message {
	h.t.Helper()
	m := h.waitLine(name)
	if m.Line != want || m.Cut != "" || m.Lost != 0 {
		h.t.Fatalf("the line is %.80q (cut %q, lost %d), want %q", m.Line, m.Cut, m.Lost, want)
	}
	return m
}

func (h *harness) giveLine(name string, pid int, line string) ipc.Message {
	h.t.Helper()
	h.nextID++
	return h.request(ipc.Message{Type: ipc.TypeChannelIn, ID: "line" + itoa(h.nextID), Service: ipc.Extension(name), PID: pid, Line: line})
}

// replyAmongLines waits for the reply to the request id, and reads on meanwhile what
// else the warden gets: a program that writes would fill what the harness keeps, and
// the reply behind it would never be read.
func (h *harness) replyAmongLines(id string) ipc.Message {
	h.t.Helper()
	for deadline := within(patience); ; {
		select {
		case r := <-h.replys:
			if r.ID == id {
				return r
			}
		case m := <-h.events:
			h.pending = append(h.pending, m)
		case <-deadline:
			h.t.Fatalf("no reply to %s; log:\n%s", id, h.logText())
		}
	}
}

// next is the next message about the service name, as one text.
func (h *harness) next(name string) string {
	h.t.Helper()
	m := h.waitFor("message about "+name, func(m ipc.Message) bool {
		return m.Service == ipc.Extension(name) || m.Proc != nil && m.Proc.Service == ipc.Extension(name)
	})
	if m.Proc != nil {
		return m.Proc.State
	}
	return strings.TrimSpace(m.Line + " " + m.Cut)
}

// echo answers each line, and says on its standard error that it began.
const echo = `echo up >&2; while read -r l; do printf 'got %s\n' "$l"; done`

// A line goes to the program and its answer comes back, whole and in order; what
// it writes on its standard error is its output.
func TestAChannelCarriesLinesBothWays(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	p := h.startAll("1", chanSpec("a", echo))[0]
	for i := range 20 {
		if r := h.giveLine("a", p.PID*(i%2), fmt.Sprintf(`{"n":%d,"x":"<é\"\\>"}`, i)); !r.OK {
			t.Fatalf("a line is refused: %+v", r)
		}
	}
	for i := range 20 {
		if m := h.wantLine("a", fmt.Sprintf(`got {"n":%d,"x":"<é\"\\>"}`, i)); m.PID != p.PID {
			t.Fatalf("the line is of the process %d, want %d", m.PID, p.PID)
		}
	}
	out := h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "o", Service: ipc.Extension("a")})
	if string(out.Stderr) != "up\n" || len(out.Stdout) != 0 {
		t.Errorf("the output is %q and %q", out.Stdout, out.Stderr)
	}
}

// Without a channel the input is empty and the output is kept, whatever another
// service has, and an unknown channel is none.
func TestAServiceWithoutAChannelIsAsBefore(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	plain := shSpec("b", "wc -c; "+sleepy)
	later := chanSpec("c", "wc -c; "+sleepy)
	later.Channel = "of a later version"
	h.startAll("1", chanSpec("a", echo), plain, later.WithID())
	for _, svc := range []ipc.Service{plain.Service, later.Service} {
		eventually(t, "the output of "+svc.Name, func() bool {
			out := h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "o", Service: svc})
			return strings.TrimSpace(string(out.Stdout)) == "0"
		})
		if r := h.request(ipc.Message{Type: ipc.TypeChannelIn, ID: "l", Service: svc, Line: "x"}); r.Code != ipc.CodeNoChannel {
			t.Errorf("a line for %s: %+v", svc.Name, r)
		}
	}
}

// What cannot be given to a program is refused with its reason, and a line for a
// run that has ended does not reach the next one.
func TestALineThatCannotBeGivenIsRefused(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	if r := h.giveLine("a", 0, "x"); r.Code != ipc.CodeUnknownService {
		t.Errorf("an unknown service: %+v", r)
	}
	first := h.startAll("1", chanSpec("a", echo))[0]
	for what, tc := range map[string]struct{ line, code string }{
		"empty": {"", ipc.CodeBadLine}, "two lines": {"a\nb", ipc.CodeBadLine}, "too long": {strings.Repeat("a", channel.ExtChannelBuffer), ipc.CodeLineTooLong},
	} {
		if r := h.giveLine("a", 0, tc.line); r.Code != tc.code {
			t.Errorf("%s: refused with %q, want %q", what, r.Code, tc.code)
		}
	}
	h.request(ipc.Message{Type: ipc.TypeRestart, ID: "r", Service: ipc.Extension("a"), Mode: ipc.StopNow})
	h.waitStateOf(ipc.Extension("a"), ipc.StateExited)
	second := h.waitStateOf(ipc.Extension("a"), ipc.StateRunning)
	if r := h.giveLine("a", first.PID, "late"); r.Code != ipc.CodeNoChannel {
		t.Errorf("a line for the run before: %+v", r)
	}
	h.giveLine("a", second.PID, "now")
	h.wantLine("a", "got now")
	h.request(ipc.Message{Type: ipc.TypeStop, ID: "s", Service: ipc.Extension("a"), Mode: ipc.StopNow})
	h.waitStateOf(ipc.Extension("a"), ipc.StateStopped)
	if r := h.giveLine("a", 0, "x"); r.Code != ipc.CodeNoChannel {
		t.Errorf("a stopped service: %+v", r)
	}
}

// The word of a start comes before the lines of the run, and the word of its end
// after them, the half line at its end included; also where runs follow each
// other at once.
func TestTheLinesOfARunStandBetweenItsStartAndItsEnd(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	h.setState("1", []ipc.LaunchSpec{chanSpec("a", `for i in 1 2 3; do echo "$i"; done; printf half`)}, nil)
	run := []string{"running", "1", "2", "3", "half unfinished", "exited"}
	for i, want := range append(append([]string{}, run...), run...) {
		if got := h.next("a"); got != want {
			t.Fatalf("message %d is %q, want %q", i, got, want)
		}
	}
}

// A line of the greatest length passes; a longer one is told by its beginning at
// once, though it has no end yet, and the lines after it pass.
func TestALineThatIsTooLongIsToldAsSuch(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	many := func(n int) string { return "head -c " + itoa(n) + " /dev/zero | tr '\\0' x; " }
	h.startAll("1", chanSpec("a", many(ipc.ExtLineMax)+"echo; "+many(ipc.ExtLineMax+1)+"read -r l; "+many(3<<20)+"echo; echo after; "+echo))
	if m := h.waitLine("a"); len(m.Line) != ipc.ExtLineMax || m.Cut != "" {
		t.Errorf("the greatest line came with %d bytes, %q", len(m.Line), m.Cut)
	}
	if m := h.waitLine("a"); m.Line != strings.Repeat("x", channel.CutKept) || m.Cut != ipc.CutTooLong {
		t.Errorf("the longer one came with %d bytes, %q", len(m.Line), m.Cut)
	}
	h.giveLine("a", 0, "go on")
	h.wantLine("a", "after")
}

// A line for a program can be longer than one that it may write: as long as what may wait
// for it, and it arrives whole.
func TestALongLineReachesTheProgramWhole(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	h.startAll("1", chanSpec("a", `echo "$(head -n 1 | wc -c | tr -d ' ')"; sleep 1000`))
	if r := h.giveLine("a", 0, strings.Repeat("a", channel.ExtChannelBuffer-1)); r.Refused() {
		t.Fatalf("refused: %s %s", r.Code, r.Error)
	}
	h.wantLine("a", itoa(channel.ExtChannelBuffer))
}

// A program that does not read its input holds up neither the keeper nor another
// service: what is given to it is kept up to the limit, then refused, and a
// graceful stop still ends it.
//
//gate:slow a stop waits a second for a program that does not read
func TestAProgramThatDoesNotReadHoldsUpOnlyItself(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	h.startAll("1", chanSpec("deaf", sleepy), chanSpec("b", echo))
	line := strings.Repeat("a", 512<<10)
	taken := 0
	for ; taken < 100; taken++ {
		if r := h.giveLine("deaf", 0, line); !r.OK {
			if r.Code != ipc.CodeChannelFull {
				t.Fatalf("refused with %+v", r)
			}
			break
		}
	}
	if taken < 7 || taken > 8 {
		t.Errorf("%d lines of 512 KiB were taken, want what fits into %d bytes", taken, channel.ExtChannelBuffer)
	}
	h.giveLine("b", 0, "x")
	h.wantLine("b", "got x")
	h.request(ipc.Message{Type: ipc.TypeStop, ID: "s", Service: ipc.Extension("deaf")})
	h.waitStateOf(ipc.Extension("deaf"), ipc.StateStopped)
}

// patientClock is the system's clock for a test that is itself what the keeper waits for: a
// wait that has a limit of a second or more goes on for as long as the test may take.
type patientClock struct{ clock.Clock }

func (c patientClock) NewTimer(d time.Duration) clock.Timer {
	if d >= time.Second {
		d = patience
	}
	return c.Clock.NewTimer(d)
}

// What the program was told before a graceful stop is in its input before it is
// interrupted.
func TestWhatWasSaidBeforeAStopIsWrittenBeforeTheInterrupt(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	// Until the gate is there the program reads nothing, however long this takes.
	h := startHarnessWith(t, l, func(c *Config) { c.System = patientClock{realClock} })
	h.hello()
	gate := filepath.Join(l.Data, "gate")
	h.startAll("1", chanSpec("a", `trap 'echo interrupted; exit 0' INT; echo ready; until [ -e `+gate+` ]; do sleep 0.02; done
		while read -r l; do echo "${#l}"; done`))
	h.wantLine("a", "ready")
	long := strings.Repeat("a", 60<<10)
	for range 4 {
		h.giveLine("a", 0, long)
	}
	h.request(ipc.Message{Type: ipc.TypeStop, ID: "s", Service: ipc.Extension("a")})
	if err := putFile(gate, ""); err != nil {
		t.Fatal(err)
	}
	// 240 KiB do not fit into the pipe: the interrupt comes after most was read.
	for i := range 3 {
		if m := h.waitLine("a"); m.Line != itoa(len(long)) {
			if i == 0 {
				t.Fatalf("the program was interrupted first: %q", m.Line)
			}
			if m.Line != "interrupted" {
				t.Fatalf("line %d is %q", i, m.Line)
			}
			break
		}
	}
	h.waitStateOf(ipc.Extension("a"), ipc.StateStopped)
}

// A program that writes without end, and a warden that reads nothing, hold up no
// other service: one that ends is started again meanwhile.
//
//gate:slow fills a connection and restarts a service several times
func TestAWardenThatDoesNotReadHoldsUpNoService(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	starts := filepath.Join(l.Data, "starts")
	h.startAll("1", shSpec("b", launchLog(starts, "b")))
	waitLaunches(t, starts, 1)
	b := waitStateFile(t, l, "the other service", func(st statefile.State) bool { return st.Services[ipc.Folder("b")].PID > 0 }).Services[ipc.Folder("b")]
	deafen := h.deafen()
	h.setState("2", []ipc.LaunchSpec{shSpec("b", launchLog(starts, "b")), chanSpec("a", "yes 0123456789012345678901234567890123456789")}, nil)
	eventually(t, "the program that writes", func() bool { return readState(t, l).Services[ipc.Extension("a")].PID > 0 })
	pause(300 * time.Millisecond) // the connection is full by then
	for n := 2; n < 5; n++ {
		if !proc.Alive(sysProcs, b.PID, b.Start) {
			t.Fatalf("the other service's process %d is gone before it is killed", b.PID)
		}
		_ = sysProcs.Signal(b.PID, syscall.SIGKILL)
		was := b.PID
		eventually(t, "the next start of the other service", func() bool {
			if next, ok := h.clk.Next(); ok && next.Sub(h.clk.Now()) <= 5*time.Minute {
				h.clk.AdvanceTo(next)
			}
			b = readState(t, l).Services[ipc.Folder("b")]
			return b.PID != was && b.PID > 0
		})
		waitLaunches(t, starts, n)
	}
	deafen()
}

// A new warden gets what the programs wrote meanwhile, in order, before the word
// of what ended.
func TestLinesWaitForTheNextWarden(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	gate := filepath.Join(l.Data, "gate")
	first := h.startAll("1", chanSpec("a", `echo one; until [ -e `+gate+` ]; do sleep 0.02; done; rm `+gate+`; echo two; echo three; printf half`))[0]
	h.wantLine("a", "one")
	h.waitNewWarden(func() {
		if err := putFile(gate, ""); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the next run", func() bool {
			pid := readState(t, l).Services[ipc.Extension("a")].PID
			return pid > 0 && pid != first.PID
		})
	})
	h.hello()
	for i, want := range []string{"two", "three", "half"} {
		if m := clocktest.Receive(t, "the line "+want, h.events); m.Type != ipc.TypeChannelOut || m.Line != want || m.PID != first.PID {
			t.Fatalf("message %d is %+v, want the line %q", i, m, want)
		}
	}
	if m := h.waitMsg(ipc.TypePendingRecords); len(m.Records) != 1 || m.Records[0].Kind != ipc.RecordServiceExited {
		t.Fatalf("the records are %+v", m.Records)
	}
	if got := h.next("a"); got != ipc.StateRunning {
		t.Errorf("before the lines of the next run comes %q, want the word of its start", got)
	}
	if m := h.wantLine("a", "one"); m.PID == first.PID {
		t.Error("the line of the next run names the process before")
	}
}

// What a keeper that ends could give nobody is told to the next one's warden.
func TestWhatNoWardenTookIsToldToTheNextKeepers(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	mark := filepath.Join(l.Data, "mark")
	h.startAll("1", chanSpec("a", `trap 'echo 1; echo 2; echo 3; : > `+mark+`; exit 0' INT; echo ready; `+idle))
	h.wantLine("a", "ready")
	h.waitNewWarden(func() { h.stopAfter(mark) })
	next := startHarness(t, l)
	next.hello()
	m := next.waitMsg(ipc.TypePendingRecords)
	i := len(m.Records) - 1
	if i < 0 || m.Records[i].Kind != ipc.RecordChannelLost || m.Records[i].Detail != "3 lines" || *m.Records[i].Service != ipc.Extension("a") {
		t.Errorf("the records are %+v", m.Records)
	}
}

// A program gets its three files and nothing else, though another service has
// pipes open.
func TestAProgramInheritsNoOtherPipe(t *testing.T) {
	t.Parallel()
	h := startHarness(t, newLayout(t))
	h.hello()
	list := `for i in 3 4 5 6 7 8 9; do if ( : >&$i ) 2>/dev/null; then echo "open $i"; fi; done; echo done; `
	h.startAll("1", chanSpec("a", echo), chanSpec("b", list+echo), shSpec("c", list+sleepy))
	h.wantLine("b", "done")
	eventually(t, "the list of the third", func() bool {
		out := h.request(ipc.Message{Type: ipc.TypeGetOutput, ID: "o", Service: ipc.Folder("c")})
		if strings.Contains(string(out.Stdout), "open") {
			t.Fatalf("the service holds %q", out.Stdout)
		}
		return strings.Contains(string(out.Stdout), "done")
	})
}

// Nor does one that starts while the connection to a warden is made inherit an end of it.
func TestAProgramInheritsNoEndOfAWardensConnection(t *testing.T) {
	t.Parallel()
	stop, made := make(chan struct{}), make(chan int)
	for range 4 {
		go func() {
			n := 0
			defer func() { made <- n }()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if a, b, err := socketPair(); err == nil {
					a.Close()
					b.Close()
					n++
				}
			}
		}()
	}
	for range 40 {
		out, err := exec.Command("/bin/sh", "-c", `for i in 3 4 5 6 7 8 9; do if ( : >&$i ) 2>/dev/null; then echo "open $i"; fi; done`).CombinedOutput()
		if err != nil || len(out) != 0 {
			t.Errorf("%v %s", err, out)
			break
		}
	}
	close(stop)
	for range 4 {
		if n := <-made; n == 0 {
			t.Error("no connection was made meanwhile")
		}
	}
}

// No pipe is left open: after runs that ended, one that something else still
// held, and starts that failed.
//
//gate:slow waits a second for a pipe that a process outside the group holds
func TestEveryPipeIsClosed(t *testing.T) { // alone, since it counts the files of this process
	open := func() int {
		fs, err := os.ReadDir("/dev/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(fs)
	}
	events := make(chan ipc.ServiceProc, 256)
	c := channel.New(nil, realClock)
	before := 0
	up := filepath.Join(t.TempDir(), "up")
	reads := "echo up > '" + up + "'; exec cat" // a shell passes over a SIGINT while it waits for its command
	for i, script := range []string{"echo warm", "echo x; exit 3", "", holder, reads} {
		if i == 1 {
			before = open()
		}
		sp := chanSpec("a", script)
		if script == "" {
			sp.Exe = "/no/such/program"
		}
		if script == holder {
			sp.Exe = "/bin/bash" // which has groups without a terminal
		}
		s := newSupervisor(supConfig{svc: sp.Service, lines: c, groups: &serviceGroups{}, noted: statefile.NewStarted(filepath.Join(t.TempDir(), "started.json")), clk: realClock, os: realClock, procs: sysProcs, out: events})
		sp.Restart.Delays = []ipc.Duration{ipc.Duration(time.Hour)}
		s.setSpec(sp, 0)
		for {
			ev := clocktest.Receive(t, "the end of the program", events)
			if ev.State == ipc.StateRunning && script == reads {
				waitLaunches(t, up, 1)
				s.stop(ipc.StopGraceful)
			}
			if ev.State == ipc.StateBackoff || ev.State == ipc.StateStopped {
				break
			}
		}
		s.shutdown()
		clocktest.Receive(t, "the end of the supervisor", s.done)
		for len(events) > 0 {
			<-events
		}
	}
	for end := realClock.Now().Add(10 * time.Second); open() > before; pause(5 * time.Millisecond) {
		if !realClock.Now().Before(end) { // well before the process that holds the channel ends
			t.Fatalf("%d files are open, %d before", open(), before)
		}
	}
}

// holder leaves a process of another group behind that holds the channel open.
const holder = `set -m; sleep 40 2>/dev/null & echo left; exit 0`

// The word of what happened meanwhile is not lost with a warden that goes while
// lines are still written to it.
func TestTheRecordsOutliveAWardenThatIsBusyWithLines(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	gate := filepath.Join(l.Data, "gate")
	h.startAll("1", chanSpec("a", `until [ -e `+gate+` ]; do sleep 0.02; done; yes 01234567890123456789012345678901234567 | head -n 28000; exit 3`))
	h.waitNewWarden(func() {
		if err := putFile(gate, ""); err != nil {
			t.Fatal(err)
		}
		waitStateFile(t, l, "the end", func(st statefile.State) bool { return len(st.PendingRecords) == 1 })
	})
	h.keeperHello()
	hear := h.deafen()
	h.sayHello("warden", "test")
	waitStateFile(t, l, "the record given to the warden", func(st statefile.State) bool { return len(st.PendingRecords) == 0 })
	h.endWarden()
	hear()
	waitStateFile(t, l, "the record again", func(st statefile.State) bool {
		return len(st.PendingRecords) == 1 && st.PendingRecords[0].Detail == "a exit 3"
	})
}

// While one warden takes over from another, a program that goes on writing has
// each line taken once.
func TestAChangeOfTheWardenLosesNoLine(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	h, _ := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	gate := filepath.Join(l.Data, "gate")
	h.startAll("1", chanSpec("a", `n=0; until [ -e `+gate+` ]; do echo $n; n=$((n+1)); [ $((n%50)) = 0 ] && sleep 0.01; done; echo end; `+idle))
	next := 0
	take := func(n int) {
		for range n {
			h.wantLine("a", itoa(next))
			next++
		}
	}
	take(200)
	writeJournal(t, l, aSwitch(byItself))
	h.send(ipc.Message{Type: ipc.TypeSwitch, ID: "u", Journal: l.SwitchJournal()})
	if r := h.replyAmongLines("u"); !r.OK {
		t.Fatalf("refused: %+v", r)
	}
	h.keeperHello()
	h.sayHello("warden", switchTo)
	take(50)
	if err := putFile(gate, ""); err != nil { // the program writes until the new warden has the lines
		t.Fatal(err)
	}
	for m := h.waitLine("a"); m.Line != "end"; m = h.waitLine("a") {
		if m.Line != itoa(next) || m.Cut != "" || m.Lost != 0 {
			t.Fatalf("the line is %.80q (cut %q, lost %d), want %d", m.Line, m.Cut, m.Lost, next)
		}
		next++
	}
}

// A switch of versions, during which no warden runs, tells the next version what
// the programs wrote for nobody.
func TestASwitchTellsWhatNoWardenTook(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	h, execs := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	h.startAll("1", chanSpec("a", `trap 'echo 1; echo 2; exit 0' INT; echo ready; `+idle))
	h.wantLine("a", "ready")
	h.mustSwitch(aSwitch(nil))
	c := h.waitExec(execs, l.NestboxExe(switchTo))
	if rs := c.state.PendingRecords; len(rs) != 1 || rs[0].Kind != ipc.RecordChannelLost || rs[0].Detail != "2 lines" {
		t.Errorf("at the hand-over the records are %+v", rs)
	}
}
