package launch

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// The session that is open first after a service starts. Which one Claude Code takes up
// again is its own choice, but for one that its record of the service names. While the
// service is stopped nestbox names there the session that messages wait for. The file is
// Claude Code's and not documented: one that is not as known is left alone, and the
// session is open once the user opens it.

// firstState is what is known of the sessions named at a folder's starts.
type firstState struct {
	// named are those not open since. One that did not open in time stays among them until
	// the user opens it, so that it is not named at every start again.
	named records.Named
	// looked is when the file was looked at for a start that is still to come.
	looked time.Time
}

// startFirst registers what names the session.
func (m *Module) startFirst(c core.Core) {
	m.firsts = map[string]*firstState{}
	c.Contribute(core.BetweenRuns(func(folder string) bool {
		spec, ok := c.Servers().Spec(folder)
		if !ok {
			return false
		}
		_, _, wants := m.wantsFirst(folder, spec, c.Facts().ClaudeInUse())
		return wants
	}, func(folder string) {
		if spec, ok := c.Servers().Spec(folder); ok {
			m.nameFirst(folder, spec, c.Facts().ClaudeInUse())
		}
	}))
	c.Contribute(core.FirstNamer(func(folder string) records.Named {
		if st := m.firsts[folder]; st != nil {
			return st.named
		}
		return nil
	}))
	c.On(core.OnFact(facts.FactSession, core.Observe, func(ch facts.Change) {
		if s, open := ch.New.(facts.Session); open {
			m.firstOpens(s.Folder, s.ID)
		}
	}))
	c.On(core.OnSignal("SessionStart", core.Observe, func(s core.Signal) { m.firstOpens(s.Folder, s.Session) })) // one whose end was not heard
	for _, f := range []facts.ServiceFact{facts.FactService, facts.FactOnline} {
		c.On(core.OnService(f, decl.HoldsSessions, core.Observe, m.firstRuns))
	}
}

func (m *Module) firstOf(folder string) *firstState {
	if m.firsts[folder] == nil {
		m.firsts[folder] = &firstState{named: records.Named{}}
	}
	return m.firsts[folder]
}

// pointerOf is the file that a service started from the spec reads: one for a service
// that starts with no session, another for one that starts with one. "" for a service that
// is one session.
func (m *Module) pointerOf(spec ipc.LaunchSpec) string {
	none, one := false, false
	for i, a := range spec.Args {
		none = none || a == claudecli.NoFirstSession
		one = one || a == "--spawn" && i+1 < len(spec.Args) && spec.Args[i+1] == "session" || a == "--spawn=session"
	}
	dir := spec.Cwd
	if real, err := fsx.RealPath(dir); err == nil {
		dir = real
	}
	switch files := m.c.Layout().BridgePointers(dir); {
	case one:
		return ""
	case none:
		return files[1]
	default:
		return files[0]
	}
}

// wantsFirst says whether the file is to be written for a session, for a service of the
// Claude Code version, and which. One that names the session already is written too: what
// it names counts for a few hours after its writing alone.
func (m *Module) wantsFirst(folder string, spec ipc.LaunchSpec, version string) (session, path string, wants bool) {
	if f, _ := records.Capability(m.c, version, "first_session"); f.Result == claudecheck.No {
		return "", "", false
	}
	if path = m.pointerOf(spec); path == "" {
		return "", "", false
	}
	if session = records.FirstSession(m.c, folder); session == "" {
		return "", "", false
	}
	_, _, err := named(path, session)
	return session, path, err == nil
}

// nameFirst names the session in the file of the folder's stopped service. It is called
// as the service's spec goes to the keeper, which can be more than once before it runs:
// Claude Code may have the file by then, so it is looked at once for a start. A service
// that did not start, as one whose folder is away or that waits for another, has it
// written again before it does, since an old record counts for nothing.
func (m *Module) nameFirst(folder string, spec ipc.LaunchSpec, version string) {
	if enabled, _ := m.c.Facts().Enabled(folder); !enabled || len(m.c.Services().Holds(ipc.Folder(folder))) > 0 {
		return
	}
	switch p, told := m.c.Servers().State(folder); {
	case !told: // the keeper has just begun and runs none
	case p.State != ipc.StateHeld && p.State != ipc.StateStopped:
		return // it runs, or the keeper starts it again by itself
	}
	st := m.firstOf(folder)
	if since := m.c.Now().Sub(st.looked); since >= 0 && since < startsWithin {
		return
	}
	st.looked = m.c.Now()
	defer m.c.Notify(core.NotifyFirstNamed, folder)
	session, path, wants := m.wantsFirst(folder, spec, version)
	if path == "" || session == "" {
		return
	}
	if !wants {
		if _, _, err := named(path, session); err != nil && !errors.Is(err, fs.ErrNotExist) {
			m.c.Log().Info("launch.first", "Claude Code's record of the service is not as known, so no session is named in it", "folder", folder, "reason", err.Error())
		}
		return
	}
	if err := writeFirst(path, session); err != nil {
		m.c.Log().WarnErr("launch.first", logx.Code(err, "first_not_named"), "the session that is to be open first could not be named to Claude Code; it is open once the user opens it",
			"folder", folder)
		return
	}
	st.named[session] = time.Time{}
	m.c.Log().Info("launch.first", "the session that is to be open first was named to Claude Code", "folder", folder, "session", session)
}

// firstRuns follows the folder's service: once it is online the session has a while to
// open.
func (m *Module) firstRuns(ch facts.Change) {
	folder, ok := ch.Service.Folder()
	st := m.firsts[folder]
	if !ok || st == nil {
		return
	}
	if p, told := m.c.Servers().State(folder); told && p.State == ipc.StateRunning {
		st.looked = time.Time{} // the next stop is another one
	}
	if v, is := ch.New.(facts.Verdict); !is || v.State != stateOnline {
		return
	}
	for session, until := range st.named {
		if until.IsZero() {
			st.named[session] = m.c.Now().Add(api.OnlineWait)
			m.c.Notify(core.NotifyFirstNamed, folder)
		}
	}
}

// firstOpens ends the wait for a session that is open.
func (m *Module) firstOpens(folder, session string) {
	if st := m.firsts[folder]; st != nil {
		delete(st.named, session)
	}
}

// startsWithin is more than a service takes to run once it was asked to.
const startsWithin = time.Minute

// stateOnline is the verdict of a folder that is online.
const stateOnline = "online"

// pointerMost is more than such a file ever held.
const pointerMost = 64 << 10

var errNoFile = errors.New("it is not a file of its own that may be written")

// named is what the file at path holds and what it is to hold to name the session.
func named(path, session string) (was, now []byte, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o200 == 0 || info.Size() > pointerMost {
		return nil, nil, errNoFile // a link, too: what it leads to is not Claude Code's alone
	}
	if was, err = os.ReadFile(path); err != nil {
		return nil, nil, err
	}
	if now, err = claudetext.NameFirst(was, session); err != nil {
		return nil, nil, err
	}
	return was, now, nil
}

var errChanged = errors.New("another program changed it meanwhile")

// writeFirst puts the file with the session's name in the place of the one there, in one
// step and with its mode, unless it changed since it was read.
func writeFirst(path, session string) error {
	was, now, err := named(path, session)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	beside := path + layout.Unfinished
	if err := os.Remove(beside); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err // of a warden that ended in between
	}
	f, err := os.OpenFile(beside, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone once it is in its place
	_, err = f.Write(now)
	if err = errors.Join(err, f.Chmod(info.Mode().Perm()), fsx.Flush(f), f.Close()); err != nil {
		return err
	}
	if again, _, err := named(path, session); err != nil || !bytes.Equal(again, was) {
		return errors.Join(errChanged, err)
	}
	return os.Rename(f.Name(), path)
}
