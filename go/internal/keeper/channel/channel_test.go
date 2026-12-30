package channel

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

var realClock = clock.Real()

// patience bounds every wait: reached only by a test that would never finish.
const patience = 2 * time.Minute

func within(d time.Duration) <-chan time.Time { return realClock.NewTimer(d).C() }

func pause(d time.Duration) { <-within(d) }

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := realClock.Now().Add(patience); !ok(); pause(2 * time.Millisecond) {
		if !realClock.Now().Before(end) {
			t.Fatalf("%s did not happen", what)
		}
	}
}

// pair is a program's side and a warden's side of a channel without a keeper.
type pair struct {
	c           *Hub
	r           *Run
	write, read *os.File // the program's ends
}

func newPair(t *testing.T) *pair {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c := New(nil, realClock)
	t.Cleanup(func() { inR.Close(); outW.Close() })
	return &pair{c: c, r: c.Start(ipc.Extension("a"), 7, inW, outR, nil), write: outW, read: inR}
}

// connect is a new warden's connection, and the other end of it.
func (p *pair) connect(t *testing.T) (*Link, net.Conn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	end := func(fd int) net.Conn {
		f := os.NewFile(uintptr(fd), "end")
		defer f.Close()
		conn, err := net.FileConn(f)
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	there := end(fds[1])
	t.Cleanup(func() { there.Close() })
	if err := there.SetReadDeadline(realClock.Now().Add(patience)); err != nil { // a line that does not come ends the test
		t.Fatal(err)
	}
	return p.c.Link(end(fds[0])), there
}

func (p *pair) kept() int {
	p.c.mu.Lock()
	defer p.c.mu.Unlock()
	return p.c.of[p.r.svc].kept
}

// next is the next message for the warden, which gives its word for each line at once.
func (p *pair) next(l *Link, there net.Conn) (ipc.Message, error) {
	m, err := ipc.ReadMessage(there)
	if err == nil && m.Type == ipc.TypeChannelOut {
		p.c.Taken(l, m.Service, 1)
	}
	return m, err
}

// keptMost is the most that is kept: the last read can bring many short lines.
const keptMost = ExtChannelBuffer + readLeast*(1+ExtLineCost)

// Every line comes once and in order, though wardens go in the middle of a line
// and nobody is there for a while; and never is more kept than the limit.
func TestNoLineIsLostOrDoubledBetweenWardens(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.Tell(p.r.svc, 7)
	const lines = 15000
	text := func(i int) string { return fmt.Sprintf("%d %s", i, strings.Repeat("x", i%200*8)) }
	go func() {
		var b strings.Builder
		for i := range lines {
			b.WriteString(text(i) + "\n")
			if b.Len() > 100_000 || i == lines-1 {
				_, _ = io.WriteString(p.write, b.String())
				b.Reset()
			}
		}
	}()
	next := 0
	for warden := 0; next < lines; warden++ {
		l, there := p.connect(t)
		p.c.Greet(l)
		p.c.OpenLines(l)
		quota := 2250 + warden*37
		for n := 0; next < lines; n++ {
			if n == quota { // it goes, and has what was written to it
				go p.c.Cut(l)
			}
			m, err := p.next(l, there)
			if err != nil {
				clocktest.Receive(t, "the end of the connection", l.ended)
				break
			}
			if m.Line != text(next) {
				t.Fatalf("line %d is %.40q, with the warden %d", next, m.Line, warden)
			}
			next++
		}
		if k := p.kept(); k > keptMost {
			t.Fatalf("%d bytes are kept", k)
		}
	}
}

// With no warden a program is read up to the limit and then waits, and goes on
// once a warden takes its lines.
func TestAProgramWaitsWhenNobodyTakesItsLines(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.Tell(p.r.svc, 7)
	line := strings.Repeat("y", 1023) + "\n"
	wrote := make(chan int, 1)
	go func() {
		n := 0
		for range 8 << 10 {
			if _, err := io.WriteString(p.write, line); err != nil {
				break
			}
			n++
		}
		wrote <- n
	}()
	eventually(t, "the limit", func() bool { return p.kept() >= ExtChannelBuffer })
	pause(20 * time.Millisecond)
	if k := p.kept(); k > keptMost || len(wrote) > 0 {
		t.Fatalf("%d bytes are kept, and the program has not waited", k)
	}
	l, there := p.connect(t)
	p.c.Greet(l)
	p.c.OpenLines(l)
	for i := range 8 << 10 {
		if m, err := p.next(l, there); err != nil || len(m.Line) != 1023 {
			t.Fatalf("line %d: %v", i, err)
		}
	}
	if n := clocktest.Receive(t, "the program to have written all", wrote); n != 8<<10 {
		t.Errorf("the program wrote %d lines", n)
	}
	p.c.Cut(l)
}

// Of the shortest lines no more are kept than a warden deals with in a few seconds.
func TestOfEndlessEmptyLinesFewAreKept(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	go func() {
		for b := []byte(strings.Repeat("\n", 64<<10)); ; {
			if _, err := p.write.Write(b); err != nil {
				return
			}
		}
	}()
	eventually(t, "the limit", func() bool { return p.kept() >= ExtChannelBuffer })
	p.c.mu.Lock()
	defer p.c.mu.Unlock()
	if p.r.lines > keptMost/ExtLineCost || cap(p.r.raw) > ExtChannelBuffer || len(p.r.marks) != 0 {
		t.Errorf("%d lines in %d bytes with %d marks", p.r.lines, cap(p.r.raw), len(p.r.marks))
	}
}

// Of programs that end again and again with nobody to take their lines, what is
// over the limit is given up at the end of a run, and its place and number told.
func TestWhatIsGivenUpIsCounted(t *testing.T) {
	t.Parallel()
	c := New(nil, realClock)
	svc := ipc.Extension("a")
	ch := &channel{}
	c.of[svc], c.turn = ch, []*channel{ch}
	full := &Run{svc: svc, pid: 1, told: true, last: true, closed: true}
	ch.runs = append(ch.runs, full)
	line := strings.Repeat("z", 1<<20-1) + "\n"
	for range 6 {
		ch.take(full, []byte(line))
	}
	ch.finish(full)
	late := &Run{svc: svc, pid: 2, told: true, last: true, closed: true}
	ch.runs = append(ch.runs, late)
	ch.take(late, []byte("a\nb\nc"))
	ch.finish(late)
	if n := c.Unsent()[svc]; n != 9 {
		t.Errorf("%d lines are named as unsent, want 9", n)
	}
	var got []string
	for r := ch.front(); r != nil; r = ch.front() {
		m, n := r.message()
		got = append(got, fmt.Sprintf("%d:%d:%d", m.PID, len(m.Line), m.Lost))
		ch.handed(r, n)
	}
	want := []string{"1:1048575:0", "1:1048575:0", "1:1048575:0", "1:1048575:0", "1:1048575:0", "1:0:1", "2:0:3"}
	if fmt.Sprint(got) != fmt.Sprint(want) || ch.kept != 0 || ch.given != ch.known {
		t.Errorf("handed over %v, want %v; %d bytes kept, %d of %d given", got, want, ch.kept, ch.given, ch.known)
	}
}

// A run's lines wait until the warden is told of its start.
func TestLinesWaitForTheWordOfTheStart(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	l, there := p.connect(t)
	p.c.Greet(l)
	p.c.OpenLines(l)
	_, _ = io.WriteString(p.write, "early\n")
	eventually(t, "the line read", func() bool { return p.kept() == 6+ExtLineCost })
	if err := p.c.Say(l, ipc.Message{Type: ipc.TypeServiceState, Proc: &ipc.ServiceProc{}}); err != nil {
		t.Fatal(err)
	}
	p.c.Tell(p.r.svc, 7)
	for _, want := range []string{ipc.TypeServiceState, ipc.TypeChannelOut} {
		if m, err := ipc.ReadMessage(there); err != nil || m.Type != want {
			t.Fatalf("%q came, %v; want %s", m.Type, err, want)
		}
	}
	p.c.Cut(l)
}

// A warden that is about to be ended has what was said to it, and its successor
// gets the lines from there on; one that reads nothing is waited for only so
// long.
//
//gate:slow the end of a warden that does not read is waited for a second
func TestTheLastWordsReachAWardenThatIsEnded(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.Tell(p.r.svc, 7)
	l, there := p.connect(t)
	if err := p.c.Say(l, ipc.Message{Type: ipc.TypeAck, ID: "w1", OK: true}); err != nil {
		t.Fatal(err)
	}
	p.c.LastWords(l, false)
	_ = there.SetReadDeadline(realClock.Now())
	fd := make([]byte, 64)
	if n, _ := unixRead(there, fd); n == 0 {
		t.Error("the acknowledgement was not written when the warden is ended")
	}
	_, _ = io.WriteString(p.write, "after\n")
	eventually(t, "the line read", func() bool { return p.kept() == 6+ExtLineCost })
	p.c.Cut(l)
	l, _ = p.connect(t) // reads nothing
	big := ipc.Message{Type: ipc.TypeOutput, Stdout: make([]byte, 2<<20)}
	if err := p.c.Say(l, big); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { p.c.LastWords(l, true); p.c.Cut(l); close(done) }()
	select {
	case <-done:
	case <-within(patience):
		t.Fatal("the end of a warden that does not read is waited for")
	}
	if p.kept() != 6+ExtLineCost {
		t.Error("the line is gone")
	}
}

// unixRead reads what is there without waiting.
func unixRead(c net.Conn, b []byte) (n int, err error) {
	raw, err := c.(syscall.Conn).SyscallConn()
	if err != nil {
		return 0, err
	}
	_ = c.SetReadDeadline(time.Time{})
	if cerr := raw.Read(func(fd uintptr) bool { n, err = unix.Read(int(fd), b); return true }); cerr != nil {
		return 0, cerr
	}
	return max(n, 0), err
}

// A program that closes its input takes nothing more, and is told of as such.
func TestAProgramThatClosesItsInput(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.read.Close()
	if err := p.c.Put(p.r.svc, 7, "x"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a refusal", func() bool { return logx.CodeOf(p.c.Put(p.r.svc, 7, "x")) == ipc.CodeNoChannel })
	p.write.Close()
	p.c.End(p.r, time.Minute)
	if _, err := p.r.out.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the output is still open: %v", err)
	}
	if _, err := p.r.in.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the input is still open: %v", err)
	}
}

// A program that closes its output goes on being told, and has nothing to say.
func TestAProgramThatClosesItsOutput(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.Tell(p.r.svc, 7)
	p.write.Close()
	clocktest.Receive(t, "the end of the output", p.r.read)
	p.c.mu.Lock()
	p.c.of[p.r.svc].front() // as the connection looks for lines
	p.c.mu.Unlock()
	if err := p.c.Put(p.r.svc, 7, "x"); err != nil {
		t.Errorf("a line is refused: %v", err)
	}
}

// A program that writes without end leaves the others their turns.
func TestEveryChannelHasItsTurn(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.Tell(p.r.svc, 7)
	go func() {
		for b := []byte(strings.Repeat("loud\n", 10<<10)); ; {
			if _, err := p.write.Write(b); err != nil {
				return
			}
		}
	}()
	eventually(t, "the limit", func() bool { return p.kept() >= ExtChannelBuffer })
	inR, inW, _ := os.Pipe()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer inR.Close()
	defer outW.Close()
	quiet := ipc.Extension("quiet")
	p.c.Start(quiet, 8, inW, outR, nil)
	p.c.Tell(quiet, 8)
	_, _ = io.WriteString(outW, "hello\n")
	eventually(t, "the other's line", func() bool { return p.c.Unsent()[quiet] == 1 })
	l, there := p.connect(t)
	p.c.Greet(l)
	p.c.OpenLines(l)
	for i := 0; ; i++ {
		m, err := ipc.ReadMessage(there)
		if err != nil || i > 10 {
			t.Fatalf("%d lines of the loud one came first, %v", i, err)
		}
		if m.Service == quiet {
			break
		}
	}
	p.c.Cut(l)
}

// What was not written when the connection is closed comes back, the message
// whose write broke off included, and the wait before that ends as soon as
// nothing is left to write.
func TestWhatIsNotWrittenComesBack(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.Tell(p.r.svc, 7)
	_, _ = io.WriteString(p.write, "line\n")
	p.write.Close()
	p.c.End(p.r, time.Minute)
	l, _ := p.connect(t)
	p.c.mu.Lock()
	p.c.queueLines(l, p.c.of[p.r.svc], 1) // for a warden that takes none any more
	p.c.mu.Unlock()
	began := realClock.Now()
	p.c.LastWords(l, false)
	if d := realClock.Now().Sub(began); d > wardenFlushWait*9/10 {
		t.Errorf("the wait with nothing to write took %s", d)
	}
	_ = p.c.Say(l, ipc.Message{Type: ipc.TypeOutput, Stdout: make([]byte, 2<<20)}, ipc.Record{Detail: "being written"})
	_ = p.c.Say(l, ipc.Message{Type: ipc.TypeAck}, ipc.Record{Detail: "waiting"}, ipc.Record{Detail: "too"})
	eventually(t, "the write", func() bool { p.c.mu.Lock(); defer p.c.mu.Unlock(); return l.writing })
	var got []string
	for _, r := range p.c.Cut(l) {
		got = append(got, r.Detail)
	}
	if fmt.Sprint(got) != "[being written waiting too]" {
		t.Errorf("what comes back is %q", got)
	}
}

// A warden that has not dealt with the lines of one channel gets no more of them, and
// everything else at once: another's lines, and what is said to it. The lines that go
// before the word of a run's end go at once, and that word stays behind them.
func TestALoudChannelHoldsUpItselfAlone(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.Tell(p.r.svc, 7)
	const lines = 3 * ipc.ExtChannelWindow
	_, _ = io.WriteString(p.write, strings.Repeat("connection closed\n", lines))
	eventually(t, "the lines read", func() bool { return p.c.Unsent()[p.r.svc] == lines })
	l, there := p.connect(t)
	p.c.Greet(l)
	p.c.OpenLines(l)
	comes := func(what string, n int, ok func(ipc.Message) bool) {
		t.Helper()
		for i := range n {
			if m, err := ipc.ReadMessage(there); err != nil || !ok(m) {
				t.Fatalf("%s: message %d is %+v, %v", what, i, m, err)
			}
		}
	}
	line := func(m ipc.Message) bool { return m.Type == ipc.TypeChannelOut && m.Service == p.r.svc }
	comes("the first of them", ipc.ExtChannelWindow, line)
	other := ipc.Extension("quiet")
	if err := p.c.Say(l, ipc.Message{Type: ipc.TypeAck, ID: "w1", OK: true}); err != nil {
		t.Fatal(err)
	}
	comes("the answer", 1, func(m ipc.Message) bool { return m.ID == "w1" })
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer inR.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer outW.Close()
	p.c.Start(other, 8, inW, outR, nil)
	p.c.Tell(other, 8)
	_, _ = io.WriteString(outW, "hello\n")
	comes("the other's line", 1, func(m ipc.Message) bool { return m.Type == ipc.TypeChannelOut && m.Service == other })
	if n := p.c.Unsent()[p.r.svc]; n != lines-ipc.ExtChannelWindow {
		t.Errorf("%d lines wait", n)
	}
	p.c.Taken(l, p.r.svc, ipc.ExtChannelWindow/2)
	comes("the next of them", ipc.ExtChannelWindow/2, line)
	p.c.LinesFirst(l, p.r.svc)
	if err := p.c.Say(l, ipc.Message{Type: ipc.TypeServiceState, Proc: &ipc.ServiceProc{Service: p.r.svc}}); err != nil {
		t.Fatal(err)
	}
	comes("the lines before its state", lines-ipc.ExtChannelWindow*3/2, line)
	comes("its state", 1, func(m ipc.Message) bool { return m.Proc != nil && m.Proc.Service == p.r.svc })
	p.c.Cut(l)
}

// Of the longest lines few are on their way at a time, and one always can be.
func TestLongLinesAreHeldBackByTheirBytes(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.Tell(p.r.svc, 7)
	go func() {
		for b := []byte(strings.Repeat("z", ipc.ExtLineMax) + "\n"); ; {
			if _, err := p.write.Write(b); err != nil {
				return
			}
		}
	}()
	l, there := p.connect(t)
	p.c.Greet(l)
	p.c.OpenLines(l)
	got := 0
	for range 20 { // the warden gives its word once it has dealt with half as much as may come
		if _, err := ipc.ReadMessage(there); err != nil {
			t.Fatal(err)
		}
		if got++; got == 2 {
			p.c.Taken(l, p.r.svc, got)
			got = 0
		}
		p.c.mu.Lock()
		if a := l.ahead[p.c.of[p.r.svc]]; a != nil && a.bytes > ipc.ExtWindowBytes {
			t.Errorf("%d bytes are on their way", a.bytes)
		}
		p.c.mu.Unlock()
	}
	p.c.Cut(l)
}

// The lines there are reach a warden that is about to be ended, though nobody hears its word
// meanwhile; and a word that is heard once its connection is gone changes nothing.
func TestTheLastWordsWaitForNoWordOfTheWarden(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.os = clocktest.New(time.Unix(0, 0)) // so the limit of the last words, a second, never comes
	p.c.Tell(p.r.svc, 7)
	const lines = 2 * ipc.ExtChannelWindow
	_, _ = io.WriteString(p.write, strings.Repeat("connection closed\n", lines))
	eventually(t, "the lines read", func() bool { return p.c.Unsent()[p.r.svc] == lines })
	l, there := p.connect(t)
	p.c.Greet(l)
	p.c.OpenLines(l)
	done := make(chan struct{})
	go func() { p.c.LastWords(l, true); p.c.Cut(l); close(done) }()
	for i := range lines {
		if _, err := ipc.ReadMessage(there); err != nil {
			t.Fatalf("line %d: %v", i, err)
		}
	}
	clocktest.Receive(t, "the last words", done)
	p.c.Taken(nil, p.r.svc, lines)
}

// A line says that its program was not read for a while, once; what came in a burst that
// was kept says nothing.
func TestALineTellsThatItsProgramWasHeldBack(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.c.Tell(p.r.svc, 7)
	go func() {
		_, _ = io.WriteString(p.write, strings.Repeat(strings.Repeat("y", 4<<10)+"\n", 2*ExtChannelBuffer/(4<<10))+"end\n")
	}()
	eventually(t, "the limit", func() bool { return p.kept() >= ExtChannelBuffer })
	pause(20 * time.Millisecond)
	l, there := p.connect(t)
	p.c.Greet(l)
	p.c.OpenLines(l)
	held, last := 0, false
	for i, line := 0, ""; line != "end"; i++ {
		m, err := p.next(l, there)
		if err != nil {
			t.Fatal(err)
		}
		if line, last = m.Line, m.Held; m.Held {
			held++
		}
		if i == 0 && !m.Held {
			t.Error("the first line does not tell it")
		}
	}
	if held == 0 || last {
		t.Errorf("%d lines told it, the last one %t", held, last)
	}
	for range 2000 {
		_, _ = io.WriteString(p.write, "a burst\n")
	}
	for range 2000 {
		if m, err := p.next(l, there); err != nil || m.Held {
			t.Fatalf("of a burst: %+v, %v", m, err)
		}
	}
	p.c.Cut(l)
}
