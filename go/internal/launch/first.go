package launch

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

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
	"nestbox/internal/logx"
)

// The session that is open first after a service starts. Which one Claude Code takes up
// again is its own choice, but for one that its record of the service names. While the
// service is stopped nestbox names there the session that messages wait for. The file is
// Claude Code's and not documented: one that is not as known is left alone, and the
// session is open once the user opens it.

// firstState is what is known of the session named at a folder's last start.
type firstState struct {
	named records.Named
	// done: the file was looked at since the service last ran.
	done bool
	// ran is the service since, zero until it runs.
	ran ipc.ServiceProc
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
	}))
	c.Contribute(core.FirstNamer(func(folder string) records.Named {
		if st := m.firsts[folder]; st != nil {
			return st.named
		}
		return records.Named{}
	}))
	c.On(core.OnFact(facts.FactSession, core.Observe, m.firstOpens))
	for _, f := range []facts.ServiceFact{facts.FactService, facts.FactOnline} {
		c.On(core.OnService(f, decl.HoldsSessions, core.Observe, m.firstRuns))
	}
}

func (m *Module) firstOf(folder string) *firstState {
	if m.firsts[folder] == nil {
		m.firsts[folder] = &firstState{}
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

// wantsFirst says whether the file is to name a session that it does not name yet, for a
// service of the Claude Code version, and which.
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
	_, now, err := named(path, session)
	return session, path, err == nil && now != nil
}

// nameFirst names the session in the file of the folder's stopped service. It is called
// as the service's spec goes to the keeper, which can be more than once before it runs:
// Claude Code may have the file by then, so it is looked at once.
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
	if st.done {
		return
	}
	st.done, st.named = true, records.Named{}
	defer m.c.Notify(core.NotifyFirstNamed, folder)
	session, path, wants := m.wantsFirst(folder, spec, version)
	if path == "" || session == "" {
		return
	}
	if wants {
		if err := writeFirst(path, session); err != nil {
			m.c.Log().WarnErr("launch.first", logx.Code(err, "first_not_named"), "the session that is to be open first could not be named to Claude Code; it is open once the user opens it",
				"folder", folder)
			return
		}
	} else if _, _, err := named(path, session); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			m.c.Log().Info("launch.first", "Claude Code's record of the service is not as known, so no session is named in it", "folder", folder, "reason", err.Error())
		}
		return
	}
	st.named = records.Named{Session: session}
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
		if st.done { // the next stop is another one
			st.done, st.ran = false, p
		}
		if p.PID != st.ran.PID && p.Restarts == st.ran.Restarts {
			st.named = records.Named{} // not a crash but a restart, with none to name
		}
		st.ran = p
	}
	if v, is := ch.New.(facts.Verdict); is && v.State == stateOnline && st.named.Session != "" && st.named.Until.IsZero() {
		st.named.Until = m.c.Now().Add(api.OnlineWait)
		m.c.Notify(core.NotifyFirstNamed, folder)
	}
}

// firstOpens ends the wait for a session that is open.
func (m *Module) firstOpens(ch facts.Change) {
	s, open := ch.New.(facts.Session)
	if st := m.firsts[s.Folder]; open && st != nil && st.named.Session == s.ID {
		st.named = records.Named{}
	}
}

// stateOnline is the verdict of a folder that is online.
const stateOnline = "online"

// pointerMost is more than such a file ever held.
const pointerMost = 64 << 10

var errNoFile = errors.New("it is not a file of its own")

// named is what the file at path holds and what it is to hold to name the session, nil
// where it names it already.
func named(path, session string) (was, now []byte, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > pointerMost {
		return nil, nil, errNoFile // a link, too: what it leads to is not Claude Code's alone
	}
	if was, err = os.ReadFile(path); err != nil {
		return nil, nil, err
	}
	if now, err = claudetext.NameFirst(was, session); err != nil {
		return nil, nil, err
	}
	if bytes.Equal(was, now) {
		return was, nil, nil
	}
	return was, now, nil
}

var errChanged = errors.New("another program changed it meanwhile")

// writeFirst puts the file with the session's name in the place of the one there, in one
// step and with its mode, unless it changed since it was read.
func writeFirst(path, session string) error {
	was, now, err := named(path, session)
	if err != nil || now == nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".nestbox-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone once it is in its place
	_, err = f.Write(now)
	if err = errors.Join(err, f.Chmod(info.Mode().Perm()), f.Sync(), f.Close()); err != nil {
		return err
	}
	if again, _, err := named(path, session); err != nil || !bytes.Equal(again, was) {
		return errors.Join(errChanged, err)
	}
	return os.Rename(f.Name(), path)
}
