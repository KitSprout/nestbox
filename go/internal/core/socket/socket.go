// Package socket is the warden's local socket: it accepts connections on
// run/warden.sock, readable by its owner only, identifies each caller from
// the operating system (its user, its process and the chain of its
// ancestors) and hands each request with the caller to the warden. Nothing a
// caller says about itself counts.
package socket

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core/opened"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// Caller is who sent a request.
type Caller struct {
	Class decl.Class
	PID   int
	UID   int
	// Folder is the short name of the service a hook or a tool process runs
	// under; "" for the other classes.
	Folder string
	// Session is the session of a hook or a tool process: its
	// backend id, or "pid:<n>" when its command line has none.
	Session string
	// Event is a hook's event, from its own command line.
	Event string
	// Why says, for a process that looks like a hook or a tool process
	// but was not taken for one, which check it failed.
	Why string
	// Partial: not all of its ancestors could be read, so a Claude Code among
	// them may have been missed.
	Partial bool
	// Hand marks a hook or a tool process of a session the user opened by
	// hand: a Claude Code session above it, of this user, whose parent is no
	// service the keeper holds and no process the keeper started. Its class
	// stays other; Session (and a hook's Event) are set. Only a hook's
	// signals are taken, by their own subscribers, and a tool process's
	// calls as the warden places the session, by Dir.
	Hand bool
	// Dir is the folder that the Claude Code process of a session opened by
	// hand runs in as its tool process or a command it runs asks: Claude Code takes the process
	// along when the session changes its folder. "" when it could not be read;
	// Why says the reason then.
	Dir string
	// RunFolder and RunSession name, for a command that a session of a service
	// runs, that service's folder and the session. They say who asks and give
	// the command no right: its class stays other.
	RunFolder, RunSession string
	// RunHand names, for a command that a session opened by hand runs, that session
	// as Session does for its tool process. RunUnknown says that the warden does not
	// know yet whether a service is above it.
	RunHand    string
	RunUnknown bool
	// Background marks a hook or a tool process of a session that nestbox opened in
	// Claude Code's background: it is the folder's, but none of its service's.
	Background bool
}

// Within is the session of a service that asks, by its tool or by a command that it runs; ""
// for any other caller.
func (c Caller) Within() string {
	if c.Class == decl.ToolProcess && !c.Hand {
		return c.Session
	}
	return c.RunSession
}

// String names the caller for logs and records.
func (c Caller) String() string {
	switch c.Class {
	case decl.Hook, decl.ToolProcess:
		return fmt.Sprintf("%s of session %s in %s", c.Class, c.Session, c.Folder)
	}
	return fmt.Sprintf("%s (pid %d)", c.Class, c.PID)
}

// Held tells whether the process pid that started at start, a start named run
// (proc.Info.Run; "" when not known), is a service the keeper holds, and its
// folder's short name.
type Held func(pid int, start time.Time, run string) (folder string, ok bool)

// Classify decides a caller's class from its process and its ancestors
// (self first) as seen by the warden running as uid:
//
//   - a tool process runs a nestbox of the data location's versions folder
//     as "nestbox mcp"; its parent is a Claude Code session whose parent
//     is a service the keeper holds;
//   - a hook runs such a nestbox as "nestbox hook <event>"; above it, within
//     the plugin's shell, a session whose parent is a held service;
//   - the nearest Claude Code above either is its session, alone: one that a
//     session of a service starts, as by a hook of the user's, is a session of
//     its own;
//   - a terminal command has no Claude Code process among its ancestors (an
//     ancestor of the same user whose command line cannot be read may be
//     Claude Code);
//   - anything else is other, a nestbox command run by a session
//     included.
//
// holder says of a pid whether it is the process that starts the services (nil: not
// known), the keeper as a rule. A would-be hook or tool process
// whose session's parent is a child of it that the warden does
// not know yet (a service just started, its state not handled yet) gets
// WhyServicesUnknown, as before the keeper's first message: it is asked to
// come back, never taken for a session opened by hand.
//
// Every process a hook or a tool process is recognised by runs as uid, so a
// process of another user can never pose as one.
func Classify(chain []proc.Info, uid int, data string, held Held, holder func(pid int) bool) Caller {
	c, _ := classify(chain, uid, data, above{held: held, holder: holder})
	return c
}

// above is what is asked of the processes above a caller: whether one is a service
// that is held or its holder, as for Classify, or a session that nestbox opened.
type above struct {
	held   Held
	holder func(pid int) bool
	opened *opened.Table
}

// classify is Classify, with the Claude Code process of the session opened by hand.
func classify(chain []proc.Info, uid int, data string, up above) (c Caller, by proc.Info) {
	c = Caller{Class: decl.Other}
	if len(chain) == 0 {
		return c, by
	}
	self := chain[0]
	c.PID, c.UID = self.PID, self.UID
	if role, event := nestboxRole(self, data); role != "" {
		limit := 2 // the tool process: its parent is the session
		if role == "hook" {
			limit = 3 // the hook: the plugin's shell may stand between
			c.Event = event
		}
		folder, session, by, why := up.service(chain, uid, limit, true)
		if why == whyNoService && session != "" {
			c.Session, c.Hand, c.Why = session, true, why
			return c, by
		}
		if why == "" {
			c.Folder, c.Session = folder, session
			c.Class = decl.ToolProcess
			if role == "hook" {
				c.Class = decl.Hook
			}
			_, c.Background = up.opened.Of(by.PID, by.Start, by.Run)
			return c, by
		}
		c.Why = why
		c.Event = ""
	}
	for _, a := range chain[1:] {
		if proc.MayBeClaude(a, uid) {
			f, session, by, why := up.service(chain, uid, len(chain), false)
			switch {
			case why == "":
				c.RunFolder, c.RunSession = f, session
			case by.PID != 0:
				c.RunHand, c.RunUnknown = sessionID(by), why == WhyServicesUnknown
			}
			return c, by
		}
	}
	if c.Why == "" {
		c.Class = decl.Terminal
	}
	return c, by
}

// nestboxRole returns "hook" with its event, or "mcp", when the process runs
// a nestbox executable of the data location's versions folder in that role.
func nestboxRole(p proc.Info, data string) (role, event string) {
	if p.Exe == "" || len(p.Args) < 2 {
		return "", ""
	}
	versions := filepath.Join(data, "versions", "nestbox") + string(filepath.Separator)
	// Linux marks a file deleted since: a session can outlive the version that
	// it was opened with.
	exe := strings.TrimSuffix(p.Exe, " (deleted)")
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	if rv, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(versions))); err == nil {
		versions = filepath.Join(rv, "nestbox") + string(filepath.Separator)
	}
	if !strings.HasPrefix(exe, versions) || filepath.Base(exe) != "nestbox" {
		return "", ""
	}
	switch {
	case p.Args[1] == "mcp" && len(p.Args) == 2:
		return "mcp", ""
	case p.Args[1] == "hook" && len(p.Args) == 3:
		return "hook", p.Args[2]
	}
	return "", ""
}

// service finds, within limit levels above the caller, a Claude Code
// session whose parent is a held service, every process on the way
// running as uid and each the parent of the one before it. When it finds a
// session but no held service above it, it returns the session and its process
// with whyNoService: one opened by hand; or with WhyServicesUnknown when the
// session's parent is a child of the process that starts the services (holder)
// that is not held yet. A session that nestbox opened has no service above it and is
// known by its process, whatever that is a child of.
//
// With nearest the first Claude Code above the caller decides alone. Claude Code runs
// its hooks and its tool servers, a subagent's too, from the session's own process, so
// that no other one of the session's stands between. Without it, for a command, one that a
// session started counts as part of what the session does.
func (up above) service(chain []proc.Info, uid, limit int, nearest bool) (folder, session string, by proc.Info, why string) {
	hand := ""
	for i := 1; i < len(chain) && i <= limit && !(nearest && hand != ""); i++ {
		p := chain[i]
		if p.UID != uid {
			return "", "", by, "an ancestor runs as another user"
		}
		if chain[i-1].PPID != p.PID {
			return "", "", by, "an ancestor is not the parent of the process below it"
		}
		if !proc.IsClaude(p) {
			continue
		}
		id := sessionID(p)
		if hand == "" {
			hand, by = id, p
		}
		if s, ok := up.opened.Of(p.PID, p.Start, p.Run); ok {
			return s.Folder, s.ID, p, ""
		}
		if i+1 >= len(chain) {
			continue
		}
		srv := chain[i+1]
		if srv.UID != uid || p.PPID != srv.PID {
			continue
		}
		if up.held != nil {
			if f, ok := up.held(srv.PID, srv.Start, srv.Run); ok {
				return f, id, p, ""
			}
		}
		if up.holder != nil && up.holder(srv.PPID) {
			return "", id, p, WhyServicesUnknown
		}
	}
	return "", hand, by, whyNoService
}

// sessionID is how the session of a Claude Code process is named.
func sessionID(p proc.Info) string {
	if id := proc.BackendID(p.Args); id != "" {
		return id
	}
	return "pid:" + strconv.Itoa(p.PID)
}

// whyNoService: a would-be hook or tool process with no service the warden
// knows above its session.
const whyNoService = "no held service above its session"

// WhyServicesUnknown is the reason given for a would-be hook or tool process
// while the warden does not know the keeper's services yet (just after it
// started): it is not taken for a hook or a tool process, and not for a
// terminal either, until a request arrives once the services are known.
const WhyServicesUnknown = "the warden does not know the keeper's services yet"

// Identify reads the caller's process and ancestors and classifies them
// (holder as for Classify).
// ready, when not nil, says whether the warden knows the keeper's services; a
// would-be hook or tool process found under none while it does not gets
// WhyServicesUnknown. cwd reads the folder a process runs in.
func Identify(p proc.Proc, pid, uid int, data string, held Held, holder func(pid int) bool, ready func() bool, cwd func(pid int) (string, error)) Caller {
	c, _ := identify(p, pid, uid, data, above{held: held, holder: holder}, ready, cwd)
	return c
}

// identify is Identify, with the Claude Code process of the session opened by hand.
func identify(p proc.Proc, pid, uid int, data string, up above, ready func() bool, cwd func(pid int) (string, error)) (Caller, proc.Info) {
	self, err := p.Get(pid)
	if err != nil {
		return Caller{Class: decl.Other, PID: pid, UID: uid, Why: "its process could not be read"}, proc.Info{}
	}
	anc, err := proc.Ancestors(p, pid)
	c, by := classify(append([]proc.Info{self}, anc...), uid, data, up)
	c.Partial = err != nil
	if c.Why == whyNoService && ready != nil && !ready() {
		c.Why = WhyServicesUnknown
	}
	c.RunUnknown = c.RunUnknown || c.RunHand != "" && ready != nil && !ready()
	if c.Hand && c.Event == "" && c.Why == whyNoService || c.RunHand != "" && !c.RunUnknown {
		if c.Dir, err = folderOf(p, by, cwd); err != nil {
			c.Dir, c.Why = "", "the folder its session runs in could not be read: "+err.Error()
		}
	}
	return c, by
}

// openingWait is how long a request is held while nestbox opens a session that the
// caller may be of: as long as the hook of a session's start waits for its answer.
// Who gives up before hears nothing; the signal of a hook is then read from the spool.
const openingWait = api.HookTimeoutSessionStart - 2*time.Second

// identify identifies who sent a request. The first hooks of a session that nestbox is
// opening, and its tool process, can come before the session is known. What may be one of
// these is held here, on its own connection, and not taken for a session opened by
// hand; past openingWait it is asked to come back.
func (s *Server) identify(pid, uid int) Caller {
	up := above{held: s.o.Held, holder: s.o.Holder, opened: s.o.Opened}
	var limit clock.Timer
	for {
		opening, changed := s.o.Opened.Opening("")
		c, by := identify(s.o.Proc, pid, uid, s.o.Data, up, s.o.Ready, s.o.Cwd)
		if !opening || !c.Hand || c.Why == WhyServicesUnknown {
			return c
		}
		if dir, err := folderOf(s.o.Proc, by, s.o.Cwd); err == nil {
			if real, err := fsx.RealPath(dir); err == nil {
				dir = real
			}
			// Where the table is another one by now, c is of the one before: look again.
			if here, now := s.o.Opened.Opening(dir); !here && now == changed {
				return c
			}
		}
		if limit == nil {
			limit = s.o.Clock.NewTimer(openingWait)
			defer limit.Stop()
		}
		select {
		case <-changed:
		case <-limit.C():
			c.Hand, c.Why = false, WhyServicesUnknown
			return c
		case <-s.stop:
			return c
		}
	}
}

// folderOf is the folder the process i runs in. One that is deleted counts as
// not read, and so does that of a process that has i's id since.
func folderOf(p proc.Proc, i proc.Info, cwd func(pid int) (string, error)) (string, error) {
	dir, err := cwd(i.PID)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return "", errors.New("it is no longer there")
	}
	if now, err := p.Get(i.PID); err != nil || now.Ended || !now.Is(i.Start, i.Run) {
		return "", errors.New("the session has ended")
	}
	return dir, nil
}

// Handler takes one request; it calls reply exactly once, maybe later and
// from another goroutine.
type Handler func(c Caller, req api.Request, reply func(api.Response))

// Options are what the service is opened with.
type Options struct {
	Proc proc.Proc
	UID  int    // the warden's user; callers of another user are refused
	Data string // the data location, for recognising nestbox's own executables
	// Held is read on the connections' goroutines; it must be safe for
	// concurrent use.
	Held Held
	// Holder says of a pid whether it is a process that starts the services, the
	// parent of each; nil: not known. Read like Held.
	Holder func(pid int) bool
	// Opened are the sessions that nestbox opened; nil: none.
	Opened *opened.Table
	// Ready says whether the warden knows the keeper's services yet (see
	// Identify); nil: always. Read like Held.
	Ready func() bool
	// Log receives the socket's refusals and failures; nil writes nothing.
	Log *logx.Logger
	// Clock times the wait before a failed accept is tried again; nil: the
	// real clock.
	Clock clock.Clock
	// Peer identifies the process at the other end of a connection; nil
	// uses the operating system (tests give their own).
	Peer func(c net.Conn) (pid, uid int, err error)
	// Cwd reads the folder a process runs in, on the connection's goroutine;
	// nil uses the operating system.
	Cwd func(pid int) (string, error)
	// Public gives an answer the form its request asks for, on the connection's
	// goroutine; nil: it is written as given.
	Public func(api.Request, api.Response) api.Response
}

// Server is the listening socket.
type Server struct {
	o    Options
	ln   net.Listener
	path string
	file os.FileInfo // the socket's own file at path, by which it is known at the end
	wg   sync.WaitGroup
	mu   sync.Mutex
	open map[net.Conn]bool
	stop chan struct{}
	once sync.Once
	// unwritten counts the answers given and not written yet; written is
	// closed when there are none, for who waits (Written).
	unwritten int
	written   chan struct{}
}

// Listen opens the socket at path, readable and writable by its owner only;
// a socket left by an earlier warden is replaced.
func Listen(path string, o Options) (*Server, error) {
	if o.Peer == nil {
		o.Peer = peerCred
	}
	if o.Cwd == nil {
		o.Cwd = proc.Cwd
	}
	if o.Clock == nil {
		o.Clock = clock.Real()
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	file, err := os.Lstat(path)
	if err == nil {
		err = os.Chmod(path, 0o600)
	}
	if err != nil {
		ln.Close()
		return nil, err
	}
	// By itself it would delete whatever is at path when it closes; Close does.
	ln.SetUnlinkOnClose(false)
	return &Server{o: o, ln: ln, path: path, file: file, open: map[net.Conn]bool{}, stop: make(chan struct{})}, nil
}

func peerCred(c net.Conn) (int, int, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, 0, errors.New("not a unix socket")
	}
	return proc.PeerCred(uc)
}

// A failed accept other than the listener's close (too many open files,
// say) is tried again after acceptRetryFirst, the wait doubling up to
// acceptRetryMax while it keeps failing, as net/http's server does.
const (
	acceptRetryFirst = 5 * time.Millisecond
	acceptRetryMax   = time.Second
)

// Serve accepts connections until ctx ends or the server is closed.
func (s *Server) Serve(ctx context.Context, h Handler) error {
	go func() {
		<-ctx.Done()
		s.Close()
	}()
	var wait time.Duration
	logged := map[string]bool{}
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				s.wg.Wait()
				return nil
			}
			if kind := acceptFailure(err); !logged[kind] {
				logged[kind] = true
				s.o.Log.WarnErr("core.socket", logx.Code(err, "accept_failed"),
					"the socket could not accept a connection; it tries again", "kind", kind)
			}
			wait = min(max(2*wait, acceptRetryFirst), acceptRetryMax)
			t := s.o.Clock.NewTimer(wait)
			select {
			case <-t.C():
			case <-s.stop:
				t.Stop()
			}
			continue
		}
		wait = 0
		s.mu.Lock()
		s.open[conn] = true
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveConn(conn, h)
			s.mu.Lock()
			delete(s.open, conn)
			s.mu.Unlock()
		}()
	}
}

// acceptFailure names the kind of a failed accept, for logging each kind
// once: the system's error number when there is one.
func acceptFailure(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	return fmt.Sprintf("%T", err)
}

// Close stops listening and ends the open connections. The socket's file goes
// with it, unless another warden has put its own in its place: one can end
// after the next has begun. It is looked at while this one still listens, as
// nothing else gets its file's number until then.
func (s *Server) Close() error {
	s.once.Do(func() {
		close(s.stop)
		if now, err := os.Lstat(s.path); err == nil && os.SameFile(now, s.file) {
			_ = os.Remove(s.path)
		}
	})
	err := s.ln.Close()
	s.mu.Lock()
	for c := range s.open {
		c.Close()
	}
	s.mu.Unlock()
	return err
}

// serveConn answers the connection's requests one at a time. Each request is
// identified on its own, against the services the warden knows when it
// arrives: a process's ancestry is cheap to read, and a connection opened
// just after a warden start, before the keeper said which services it holds,
// is then not judged by an empty table for its whole life.
func (s *Server) serveConn(conn net.Conn, h Handler) {
	defer conn.Close()
	pid, uid, err := s.o.Peer(conn)
	if err != nil {
		s.o.Log.WarnErr("core.socket", logx.Code(err, "peer_unreadable"), "the caller of a connection could not be read")
		return
	}
	if uid != s.o.UID {
		s.o.Log.Warn("core.refuse", "refused_user", "a caller of another user was refused", "pid", pid, "uid", uid)
		// The request is read first and dropped: a refusal written and the
		// connection closed before the caller wrote its request would make
		// that write fail, and the caller would never read the refusal.
		var req api.Request
		if err := api.ReadMessage(conn, &req); errors.Is(err, io.EOF) {
			return
		}
		api.WriteMessage(conn, api.Fail(&api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed,
			Message: "nestbox answers only its own user."}))
		return
	}
	in := bufio.NewReader(conn)
	for {
		var req api.Request
		if err := api.ReadMessage(in, &req); err != nil {
			if !errors.Is(err, io.EOF) {
				api.WriteMessage(conn, api.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage,
					Message: "The request could not be read."}))
			}
			return
		}
		caller := s.identify(pid, uid)
		a := &answer{s: s, given: make(chan api.Response, 1)}
		h(caller, req, a.give)
		// A caller that goes before its answer comes, which can be days for a request that is
		// held, takes the connection along. It sends nothing more until then, so what is read
		// here is the beginning of its next request.
		ended := make(chan error, 1)
		go func() { _, err := in.Peek(1); ended <- err }()
		var err error
		select {
		case r := <-a.given:
			if s.write(conn, req, r) != nil {
				return
			}
			select {
			case err = <-ended:
			case <-s.stop:
				return
			}
		case err = <-ended:
			if err == nil { // it did not wait for the answer to begin the next request
				select {
				case r := <-a.given:
					err = s.write(conn, req, r)
				case <-s.stop:
					return
				}
			}
		case <-s.stop:
			return
		}
		if err != nil {
			a.drop()
			return
		}
	}
}

// answer is the answer to one request, until the caller is gone.
type answer struct {
	s     *Server
	mu    sync.Mutex
	gone  bool
	given chan api.Response
}

func (a *answer) give(r api.Response) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.gone {
		a.s.given(1)
		a.given <- r
	}
}

// drop has an answer that comes from now on, or that nobody wrote, not be waited for.
func (a *answer) drop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gone = true
	select {
	case <-a.given:
		a.s.given(-1)
	default:
	}
}

// write writes the answer r to req, or that it is too large.
func (s *Server) write(conn net.Conn, req api.Request, r api.Response) error {
	defer s.given(-1)
	if s.o.Public != nil {
		r = s.o.Public(req, r)
	}
	err := api.WriteMessage(conn, r)
	if errors.Is(err, api.ErrTooLarge) { // nothing was written yet
		s.o.Log.WarnErr("core.socket", logx.Code(err, api.CodeTooLarge), "an answer was too large to send", "op", req.Op)
		err = api.WriteMessage(conn, api.Fail(&api.Error{Code: api.CodeTooLarge, Exit: api.ExitError,
			Message: fmt.Sprintf("The answer is over the %d MiB nestbox gives at once.", api.MaxMessage>>20),
			Where:   "Ask for less of it, with --since or --limit where the command has them."}))
	}
	return err
}

// given counts an answer given (1) or written (-1).
func (s *Server) given(d int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unwritten += d; s.unwritten == 0 && s.written != nil {
		close(s.written)
		s.written = nil
	}
}

// Written waits until every answer given so far is written, or ctx ends.
func (s *Server) Written(ctx context.Context) {
	s.mu.Lock()
	if s.unwritten == 0 {
		s.mu.Unlock()
		return
	}
	if s.written == nil {
		s.written = make(chan struct{})
	}
	written := s.written
	s.mu.Unlock()
	select {
	case <-written:
	case <-ctx.Done():
	}
}

// SpooledAncestor is one recorded ancestor of a hook that wrote its signal
// to the spool: its parent first.
type SpooledAncestor struct {
	PID       int
	PPID      int
	Start     time.Time
	Run       string // the name of the start (proc.Info.Run); "" where none was recorded
	BackendID string
	Claude    bool // it is Claude Code; no ancestor says so in the spool of an earlier version
}

// Spooled is a hook signal read back from the spool.
type Spooled struct {
	Event     string
	ID        string
	At        time.Time
	Payload   json.RawMessage
	Ancestors []SpooledAncestor
}

// MayBeSession reports whether the hook that recorded these ancestors can have run in the
// i-th: the nearest Claude Code alone; any, where none is marked as one, as an earlier
// version recorded them.
func MayBeSession(anc []SpooledAncestor, i int) bool {
	nearest := slices.IndexFunc(anc, func(a SpooledAncestor) bool { return a.Claude })
	return nearest < 0 || i == nearest
}

// PlaceSpooled finds the session among a spooled signal's recorded
// ancestors whose parent is a held service, as the caller check does for a
// live hook; "" when there is none.
func PlaceSpooled(anc []SpooledAncestor, held Held) (folder, session string) {
	for i := 0; i+1 < len(anc); i++ {
		c, srv := anc[i], anc[i+1]
		if !MayBeSession(anc, i) || c.PPID != srv.PID {
			continue
		}
		f, ok := held(srv.PID, srv.Start, srv.Run)
		if !ok {
			continue
		}
		id := c.BackendID
		if id == "" {
			id = "pid:" + strconv.Itoa(c.PID)
		}
		return f, id
	}
	return "", ""
}

// PlaceOpened is PlaceSpooled for a session that nestbox opened, which has no service
// above it: the nearest of the recorded ancestors that is the process of one.
func PlaceOpened(anc []SpooledAncestor, t *opened.Table) (s opened.Session, ok bool) {
	for i, a := range anc {
		if s, ok = t.Of(a.PID, a.Start, ""); ok && MayBeSession(anc, i) {
			return s, true
		}
	}
	return opened.Session{}, false
}

// SignalIDs are the ids of the latest hook signals taken, oldest first, to
// drop a signal that arrives twice: once over the socket and once from the
// spool.
type SignalIDs struct {
	seen  map[string]bool
	order []string
	max   int
}

// NewSignalIDs remembers up to max ids.
func NewSignalIDs(max int) *SignalIDs { return &SignalIDs{seen: map[string]bool{}, max: max} }

// Take reports whether id is new, and remembers it; "" is always new.
func (s *SignalIDs) Take(id string) bool {
	if id == "" {
		return true
	}
	if s.seen[id] {
		return false
	}
	if len(s.order) == s.max {
		delete(s.seen, s.order[0])
		s.order = s.order[1:]
	}
	s.seen[id] = true
	s.order = append(s.order, id)
	return true
}
