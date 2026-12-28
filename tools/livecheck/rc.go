package main

// The Remote Control sessions and environments the run made, so that they
// can be archived in the Claude app afterwards: the run cannot archive them.
// They are read from what the instance records, before its data goes:
//
//   - sessions --all --json: every session nestbox registered, by its id,
//     which for a session of a service is the backend id Claude Code was
//     started with (--session-id cse_...), with its address, title, folder
//     and state;
//   - each folder's service logs under <data>/logs/services/<kind>/<folder>/,
//     and those of a version before 0.5.0 under <data>/logs/nests/<folder>/: the
//     service's debug log says "Registered, server environmentId=<id>" at
//     each start, and each session's own debug log is named
//     debug-cse_<id>.log beside it;
//   - bridge-pointer.json in Claude Code's per-folder data, written by the
//     service: its environmentId and sessionId (the Claude app's form), while
//     the folder is listed.
//
// The Claude app names a session session_<id> where nestbox and Claude
// Code's process name it cse_<id>, the part after the prefix the same.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// rcSession is one Remote Control session, by the part of its id after the
// prefix.
type rcSession struct {
	Suffix, Folder, Address, Title, State string
	From                                  []string
}

// rcRecord gathers what was found; gathering again adds to it.
type rcRecord struct {
	sessions map[string]*rcSession
	envs     map[string]string // environment id -> folder
}

const (
	cseSessionPrefix = "cse_"
	appSessionPrefix = "session_"
	// registeredLine is the service's debug log line naming its environment.
	registeredLine = "[bridge:init] Registered, server environmentId="
)

var (
	idChars     = regexp.MustCompile(`^[A-Za-z0-9_-]+`)
	sessionFile = regexp.MustCompile(`^debug-cse_([A-Za-z0-9_-]+)\.log$`)
)

// suffixOf is a session id without its prefix, "" when it is of neither
// form.
func suffixOf(id string) string {
	for _, p := range []string{cseSessionPrefix, appSessionPrefix} {
		if s, ok := strings.CutPrefix(id, p); ok && idChars.FindString(s) == s && s != "" {
			return s
		}
	}
	return ""
}

func (r *rcRecord) session(suffix, from string) *rcSession {
	if r.sessions == nil {
		r.sessions = map[string]*rcSession{}
	}
	s := r.sessions[suffix]
	if s == nil {
		s = &rcSession{Suffix: suffix}
		r.sessions[suffix] = s
	}
	if !contains(s.From, from) {
		s.From = append(s.From, from)
	}
	return s
}

func (r *rcRecord) env(id, folder string) {
	if r.envs == nil {
		r.envs = map[string]string{}
	}
	if id != "" && (r.envs[id] == "" || folder != "") {
		r.envs[id] = folder
	}
}

// addList adds the sessions of sessions --all --json.
func (r *rcRecord) addList(d sessionsDoc) {
	for _, row := range append(slices.Clone(d.Sessions), d.Older...) {
		sfx := suffixOf(row.ID)
		if sfx == "" {
			continue
		}
		s := r.session(sfx, "the session list")
		s.Folder, s.State = row.Folder, row.State
		if a := str(row.Address); a != "" {
			s.Address = a
		}
		if t := str(row.Title); t != "" {
			s.Title = t
		}
	}
}

// addLogs reads a folder's service log folder: the environments its debug
// logs name and the sessions whose own debug logs lie there.
func (r *rcRecord) addLogs(folder, dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		name := e.Name()
		if m := sessionFile.FindStringSubmatch(name); m != nil {
			s := r.session(m[1], "the logs")
			if s.Folder == "" {
				s.Folder = folder
			}
			continue
		}
		if strings.HasPrefix(name, "debug") && e.Type().IsRegular() {
			for _, id := range registeredIn(filepath.Join(dir, name)) {
				r.env(id, folder)
			}
		}
	}
}

// registeredIn lists the environment ids a service's debug log registered
// as.
func registeredIn(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		_, rest, ok := strings.Cut(sc.Text(), registeredLine)
		if id := idChars.FindString(rest); ok && id != "" && !contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// addPointer reads a folder's bridge-pointer.json.
func (r *rcRecord) addPointer(folder, path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var p struct {
		EnvironmentID string `json:"environmentId"`
		SessionID     string `json:"sessionId"`
	}
	if json.Unmarshal(b, &p) != nil {
		return
	}
	r.env(p.EnvironmentID, folder)
	if sfx := suffixOf(p.SessionID); sfx != "" {
		s := r.session(sfx, "the bridge pointer")
		if s.Folder == "" {
			s.Folder = folder
		}
	}
}

func (r rcRecord) empty() bool { return len(r.sessions) == 0 && len(r.envs) == 0 }

// lines are the sessions and environments, one a line, by folder.
func (r rcRecord) lines(host string) []string {
	if r.empty() {
		return []string{"none found"}
	}
	var ss []*rcSession
	for _, s := range r.sessions {
		ss = append(ss, s)
	}
	sort.Slice(ss, func(i, j int) bool {
		if ss[i].Folder != ss[j].Folder {
			return ss[i].Folder < ss[j].Folder
		}
		return ss[i].Suffix < ss[j].Suffix
	})
	var out []string
	for _, s := range ss {
		ln := fmt.Sprintf("session %s%s (nestbox: %s%s), folder %s", appSessionPrefix, s.Suffix, cseSessionPrefix, s.Suffix, orNone(s.Folder))
		if s.Address != "" {
			ln += ", address " + s.Address
		}
		if s.Title != "" {
			ln += fmt.Sprintf(", titled %q", s.Title)
		}
		if s.State != "" {
			ln += ", " + s.State
		}
		out = append(out, ln+"; from "+strings.Join(s.From, ", "))
	}
	var envs []string
	for id := range r.envs {
		envs = append(envs, id)
	}
	sort.Slice(envs, func(i, j int) bool {
		if r.envs[envs[i]] != r.envs[envs[j]] {
			return r.envs[envs[i]] < r.envs[envs[j]]
		}
		return envs[i] < envs[j]
	})
	for _, id := range envs {
		out = append(out, fmt.Sprintf("environment %s, Remote Control environment %s/%s", id, host, orNone(r.envs[id])))
	}
	return out
}

// runFolders are the run's folders by short name.
func (l *live) runFolders() map[string]string {
	return map[string]string{entryName: l.p.Entry, workName: l.p.Work, mailName: l.p.Mail, expireName: l.p.Expire}
}

// gatherRC reads the sessions and environments the instance records, adds
// them to the run's record and writes what it found into the capture. It
// reads only.
func (l *live) gatherRC(ctx context.Context) []string {
	l.printf("== the Remote Control sessions the run made, read from the instance's records\n")
	var out []string
	r := l.nestbox(ctx, false, false, false, "sessions", "--all", "--limit", "0", "--json")
	l.record(l.commandLine(step{args: []string{"sessions", "--all", "--limit", "0", "--json"}}), r)
	if !ended(r) {
		out = append(out, "sessions --all --json did not answer")
	} else if d, err := parseSessions(r.Stdout); err != nil {
		out = append(out, "sessions --all --json did not read: "+err.Error())
	} else {
		l.rc.addList(d)
	}
	for _, logs := range serviceLogs(l.p.Data) {
		ents, _ := os.ReadDir(logs)
		for _, e := range ents {
			if e.IsDir() {
				l.rc.addLogs(e.Name(), filepath.Join(logs, e.Name()))
			}
		}
	}
	for short, dir := range l.runFolders() {
		for _, sp := range spellings(dir) {
			// The second is of a service that starts with no session.
			for _, name := range []string{"bridge-pointer.json", "bridge-pointer.host.json"} {
				l.rc.addPointer(short, filepath.Join(l.p.ProjectsDir, projectDirName(sp), name))
			}
		}
	}
	for _, ln := range l.rc.lines(l.cfg.HostName) {
		l.printf("%s\n", ln)
	}
	l.printf("(the Claude app names a session session_<id>, nestbox and Claude Code's process cse_<id>, the <id> the same)\n")
	return out
}

// serviceLogs are the folders that hold a folder of logs for each folder's service.
func serviceLogs(data string) []string {
	logs := filepath.Join(data, "logs")
	return []string{filepath.Join(logs, "services", "entry"), filepath.Join(logs, "services", "folder"), filepath.Join(logs, "nests")}
}

// copyPrefix and copySuffix form the name of a session's transcript copy in
// Claude Code's child-logs folder: bridge-transcript-<id>.jsonl, the id the
// one the service started the session with (cse_<id>).
const (
	copyPrefix = "bridge-transcript-"
	copySuffix = ".jsonl"
)

// runCopyNames are the names of the transcript copies of the sessions the
// run recorded, sorted.
func (l *live) runCopyNames() []string {
	var out []string
	for sfx := range l.rc.sessions {
		out = append(out, copyPrefix+cseSessionPrefix+sfx+copySuffix)
	}
	sort.Strings(out)
	return out
}

// removeRunCopies removes, after uninstall, the transcript copies named by
// the sessions the run recorded, and nothing else in that folder; it says
// what it removed and returns what it could not.
func (l *live) removeRunCopies() []string {
	var left []string
	removed := 0
	for _, n := range l.runCopyNames() {
		f := filepath.Join(l.p.ChildLogs, n)
		fi, err := os.Lstat(f)
		if err != nil {
			continue
		}
		if !fi.Mode().IsRegular() {
			left = append(left, f+" is not a file; left as it is")
			continue
		}
		if err := os.Remove(f); err != nil {
			left = append(left, "the run's session copy "+f+": "+err.Error())
			continue
		}
		removed++
		l.printf("removed %s\n", f)
	}
	if removed == 0 {
		l.printf("no transcript copy of the run's %d sessions in %s\n", len(l.rc.sessions), l.p.ChildLogs)
	}
	return left
}

// recordRC is the step that reads them while every log is still there.
func (l *live) recordRC() []string {
	out := l.gatherRC(l.context())
	if l.rc.empty() {
		out = append(out, "no Remote Control session or environment was found in the instance's records")
	}
	return out
}
