package main

// An update of a running instance. With --from the instance is installed with
// an older nestbox, gets its folder, an extension and a message with it, and
// is then brought to the build under test. That build is in no release, so
// nestbox itself would not fetch it: the run places it where a release is
// placed and writes, into the state file of the instance's keeper while it is
// stopped, the trial that an update asks the keeper for. The older keeper
// goes on with it at its start, as after a restart of the host in the middle
// of an update, and everything after that is nestbox's own doing: the new
// warden on trial, each service restarted when idle, the new keeper on trial,
// bin/nestbox last.
//
// The keeper gives a warden on trial 60 seconds for its hello and starts the
// services from its stored state after 90 seconds without one. The first two
// starts of the trial therefore say nothing (startScript), so that the
// services of the older version run before the third brings the new warden, as
// they do in an update.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	trialKey, modeKey = "update.trial", "update.nestbox"
	// trialTime is the shortest trial, set before install for both versions.
	trialTime = time.Minute
	// updateReason is why nestbox restarts a service after an update.
	updateReason = "nestbox_update"
	// servicesWait is how long the older keeper may take to start the services
	// from its stored state: the 90 seconds it waits for a warden, and as much
	// again for their processes.
	servicesWait = 3 * time.Minute
	// wardenWait is how long the new warden may then take to answer: the 30
	// seconds before the trial's third start and the 60 it has for its hello,
	// and as much again.
	wardenWait = 3 * time.Minute
	// specWait is how long a new warden looks for the services' start options
	// before it restarts one without waiting for the others.
	specWait = time.Minute
	// updatePoll is how often the change is looked at: an idle service is
	// restarted within a second or two of the new warden's start.
	updatePoll = 500 * time.Millisecond
)

// restWait is how long the rest of the update may take: the trials of the
// warden and the keeper, a health request (every 30 seconds) before and after
// each, and the services online again.
func (c Config) restWait() time.Duration { return 4*trialTime + c.OnlineWait }

// hostText is host.toml as the run writes it before install. With --from the
// older version may not update itself to a release meanwhile, and the trials
// take as short as they may.
func (c Config) hostText() string {
	text := fmt.Sprintf("host_name = %q\n", c.HostName)
	if c.From != "" {
		text += fmt.Sprintf("\n[update]\nnestbox = \"off\"\ntrial = %q\n", spanArg(trialTime))
	}
	return text
}

// placed is where a version's executable lies in the instance.
func (l *live) placed(version string) string {
	return filepath.Join(l.p.Versions, version, "nestbox")
}

// updateSteps bring the instance from the older version to the build under
// test, after install and the add of work, which the older one ran too.
func (l *live) updateSteps() []step {
	const oldV, newV = "<older>", "<new>" // read by the step before install
	bin, exe := l.p.Bin, l.placed(newV)
	both := entryName + " and " + workName
	return []step{
		{name: "what the older version holds", action: (*live).olderHolds,
			plan: []string{
				bin + " version --json, status --json, folders --json, settings --json",
				"check: it is " + oldV + ", " + both + " are online, " + trialKey + " is " + spanArg(trialTime) + ", as host.toml has it",
				bin + " changes, inbox and events, each --all --json; sessions --all --limit 0 --json; folders history --json",
				"their rows are kept, to be looked for after the update; the inbox holds " + noticeText,
			}},
		{name: "the new version starts beside the older services", action: (*live).startNewWarden, stop: true,
			plan: []string{
				"launchctl bootout " + l.cfg.target(l.p.Label) + "; wait until it is not loaded",
				"copy " + l.cfg.Exe + " to " + exe + " and run its version --json",
				"write " + l.startScript(newV) + ", which ends without a word until " + l.goFile(newV) + " is there, then runs the copy",
				"write into " + l.p.KeeperFile + ", or " + filepath.Base(l.p.KeeperState) + " beside it before 0.5.0, as warden_versions.trial, the trial of " + newV + " with that script, " + spanArg(trialTime) + " long",
				"launchctl bootstrap " + l.cfg.domain() + " " + l.p.Plist,
				fmt.Sprintf("wait until that file names a running service of %s (the older keeper starts them after 90 seconds; up to %s)", both, servicesWait),
				"write " + l.goFile(newV),
				fmt.Sprintf("every %s, with the older command still at %s: status --json, up to %s until %s answers and then up to %s until", updatePoll, bin,
					wardenWait, newV, l.cfg.OnlineWait+specWait),
				"  " + both + " are online and no service runs " + oldV + "; from the first answer on:",
				"check: each answer lists " + both + "; folders --json and folders, asked at the first one, list them too",
				"check: each service was restarted for " + updateReason + ", by nestbox itself",
			}},
		{name: "the keeper and bin/nestbox follow", action: (*live).finishUpdate, stop: true,
			plan: []string{
				bin + " settings set " + modeKey + " auto  [terminal]: the older command to the new warden; with off the keeper stays",
				"check: " + bin + " version --json, still of " + oldV + ", names " + newV + " as switching_to",
				fmt.Sprintf("wait until %s is a link to %s, up to %s; %s status --json meanwhile lists %s", bin, exe, l.cfg.restWait(), bin, both),
				"check: that keeper runs then; " + newV + " is on no list of versions that failed",
				"wait until " + both + " are online again (the new keeper starts them anew)",
			}},
		{name: "after the update", action: (*live).afterUpdate, plan: []string{
			"check: " + bin + " version --json: " + newV + ", nothing switching, no folder on another version",
			"check: " + bin + " status --verbose --json: schema 3, " + newV + ", no folder on another version; folders lists " + both,
			"check: ps shows the keeper and the warden of " + newV + " and no process of " + filepath.Join(l.p.Versions, oldV),
			"check: every row kept is there; " + trialKey + " is " + spanArg(trialTime) + "; the extension is there, " + workName + " takes its messages,",
			"  and the inbox of " + workName + " holds " + noticeText + " once, unread",
			"check: no event is open that was not open before, and none says that a version was rolled back",
		}},
	}
}

func (l *live) startScript(version string) string {
	return filepath.Join(l.p.Versions, version, "livecheck-start")
}
func (l *live) goFile(version string) string {
	return filepath.Join(l.p.Versions, version, "livecheck-go")
}

// --- the two versions

var releaseForm = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// newer says whether the release version a is above b.
func newer(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}

// versionDoc is the part of version --json the run reads, from the form of 0.4 or the one
// after it.
type versionDoc struct {
	Version     string   `json:"version"`
	SwitchingTo string   `json:"switching_to"`
	OtherIn     []string `json:"other_version_in"`
}

func (d *versionDoc) UnmarshalJSON(b []byte) error {
	type former versionDoc
	var v struct {
		former
		Nestbox *struct {
			Switch *struct {
				To string `json:"to"`
			} `json:"switch"`
			Others []struct {
				Folder string `json:"folder"`
			} `json:"folders_on_other_version"`
		} `json:"nestbox"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*d = versionDoc(v.former)
	if n := v.Nestbox; n != nil {
		if n.Switch != nil {
			d.SwitchingTo = n.Switch.To
		}
		for _, o := range n.Others {
			d.OtherIn = append(d.OtherIn, o.Folder)
		}
	}
	return nil
}

// versionOf runs an executable's version --json.
func (l *live) versionOf(exe string) (versionDoc, []string) {
	s := step{args: []string{"version", "--json"}}
	r := l.runExe(l.context(), exe, s)
	l.record(l.lineOf(exe, s), r)
	out := l.outputProblems(r, false, 0)
	var d versionDoc
	if err := json.Unmarshal([]byte(r.Stdout), &d); err != nil && ended(r) {
		out = append(out, "version --json did not read: "+err.Error())
	}
	return d, out
}

// versionsStep reads which versions the two executables are, before install.
func (l *live) versionsStep() step {
	return step{name: "the two versions", stop: true, action: (*live).readVersions,
		plan: []string{
			l.cfg.From + " version --json",
			l.cfg.Exe + " version --json",
			"check: both are release versions, X.Y.Z, and the second is above the first (the build takes its version from",
			"  -ldflags \"-X nestbox/internal/app.version=X.Y.Z\"; without it nestbox takes no build for a newer one)",
		}}
}

func (l *live) readVersions() []string {
	from, out := l.versionOf(l.cfg.From)
	to, p := l.versionOf(l.cfg.Exe)
	if out = append(out, p...); len(out) > 0 {
		return out
	}
	for _, v := range []string{from.Version, to.Version} {
		if !releaseForm.MatchString(v) {
			out = append(out, fmt.Sprintf("the version %q is not of the form X.Y.Z; a build takes one with -ldflags \"-X nestbox/internal/app.version=X.Y.Z\"", v))
		}
	}
	if len(out) == 0 && !newer(to.Version, from.Version) {
		out = append(out, fmt.Sprintf("the build under test is %s, not above %s", to.Version, from.Version))
	}
	l.oldVer, l.newVer = from.Version, to.Version
	return out
}

// --- the answers of either form

// olderStatus reads status --json in the form before --verbose, in which the
// host is an object and a folder is named by short, as the present one.
// form is the schema; ok is false for any other answer.
func olderStatus(s string) (d statusDoc, form int, ok bool) {
	var o struct {
		Schema int `json:"schema"`
		Host   *struct {
			Name          string          `json:"name"`
			Version       string          `json:"nestbox_version"`
			SystemService json.RawMessage `json:"system_service"`
		} `json:"host"`
		Folders []map[string]any `json:"folders"`
		Events  []eventRow       `json:"events"`
	}
	if json.Unmarshal([]byte(s), &o) != nil || o.Host == nil {
		return d, 0, false
	}
	d.Host, d.Version, d.Folders, d.Events = o.Host.Name, o.Host.Version, o.Folders, o.Events
	_ = json.Unmarshal(o.Host.SystemService, &d.SystemService)
	for _, f := range d.Folders {
		f["folder"] = f["short"]
	}
	return d, o.Schema, true
}

// listNames are the members that hold a list's rows, in either form.
var listNames = []string{"rows", "folders", "messages", "changes", "events", "sessions", "days"}

// listRows are the rows of a list's JSON, in either form.
func listRows(s string) ([]map[string]any, error) {
	var d map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &d); err != nil {
		return nil, err
	}
	for _, name := range listNames {
		var rows []map[string]any
		if v, ok := d[name]; ok && json.Unmarshal(v, &rows) == nil {
			return rows, nil
		}
	}
	return nil, errors.New("it holds no list")
}

// unlisted are the run's two folders that rows do not name.
func unlisted(rows []map[string]any) []string {
	var out []string
	for _, short := range []string{entryName, workName} {
		if !slices.ContainsFunc(rows, func(f map[string]any) bool { return f["folder"] == short || f["short"] == short }) {
			out = append(out, short)
		}
	}
	return out
}

// keptLists are the lists whose rows the update has to keep, with what names
// a row.
var keptLists = []struct {
	args []string
	key  []string
}{
	{[]string{"changes", "--all", "--json"}, []string{"id"}},
	{[]string{"inbox", "--all", "--json"}, []string{"id"}},
	{[]string{"events", "--all", "--json"}, []string{"id"}},
	{[]string{"sessions", "--all", "--limit", "0", "--json"}, []string{"id"}},
	{[]string{"folders", "history", "--json"}, []string{"day", "folder"}},
}

// rowKeys reads one of those lists.
func (l *live) rowKeys(args, key []string) ([]string, []string) {
	r, out := l.call(false, args...)
	if !ended(r) {
		return nil, out
	}
	rows, err := listRows(r.Stdout)
	if err != nil {
		return nil, append(out, join(args)+" did not read: "+err.Error())
	}
	var keys []string
	for _, row := range rows {
		var parts []string
		for _, k := range key {
			parts = append(parts, fmt.Sprint(row[k]))
		}
		keys = append(keys, strings.Join(parts, " "))
	}
	return keys, out
}

// trialSetting checks that the setting written before install is in force.
func (l *live) trialSetting() []string {
	r, out := l.leftOut("only "+trialKey+" is looked at", "settings", "--json")
	if !ended(r) {
		return out
	}
	v, _ := settingValue(r.Stdout, trialKey)
	// The form before --verbose has the value as text, quotes and all.
	if d, err := time.ParseDuration(strings.Trim(v, `\"`)); err != nil || d != trialTime {
		out = append(out, fmt.Sprintf("%s is %s, not %s", trialKey, orNone(v), spanArg(trialTime)))
	}
	return out
}

// foldersListed asks for the folders both ways.
func (l *live) foldersListed() []string {
	r, out := l.call(false, "folders", "--json")
	if ended(r) {
		rows, err := listRows(r.Stdout)
		if err != nil {
			out = append(out, "folders --json did not read: "+err.Error())
		} else if gone := unlisted(rows); len(gone) > 0 {
			out = append(out, "folders --json does not list "+strings.Join(gone, " and "))
		}
	}
	r, p := l.call(false, "folders")
	if out = append(out, p...); ended(r) {
		for _, short := range []string{entryName, workName} {
			out = append(out, rowWith(r.Stdout, short, "enabled", "folders")...)
		}
	}
	return out
}

// --- the steps

func (l *live) olderHolds() []string {
	v, out := l.versionOf(l.p.Bin)
	if v.Version != l.oldVer {
		out = append(out, fmt.Sprintf("bin/nestbox is %s, not %s", orNone(v.Version), l.oldVer))
	}
	r, p := l.call(false, "status", "--json")
	out = append(out, p...)
	if _, form, ok := olderStatus(r.Stdout); ok {
		l.printf("status --json of %s has the schema %d\n", l.oldVer, form)
	}
	d, _, ok := l.status(l.context())
	if !ok {
		return append(out, "status --json did not answer")
	}
	for _, short := range []string{entryName, workName} {
		if st := d.folderState(short); st != "online" {
			out = append(out, short+" is "+orNotListed(st)+", not online")
		}
	}
	for _, e := range d.Events {
		if e.State == "open" || e.State == "" { // as in unexpectedEvents
			l.openBefore = append(l.openBefore, e.Code)
		}
	}
	out = append(out, l.foldersListed()...)
	out = append(out, l.trialSetting()...)
	l.kept = map[string][]string{}
	for _, k := range keptLists {
		keys, p := l.rowKeys(k.args, k.key)
		out = append(out, p...)
		l.kept[join(k.args)] = keys
		l.printf("%s: %d rows kept\n", join(k.args), len(keys))
	}
	r, p = l.call(false, "inbox", "--folder", workName, "--json")
	if out = append(out, p...); ended(r) && !strings.Contains(r.Stdout, noticeText) {
		out = append(out, "the inbox of "+workName+" does not hold "+noticeText)
	}
	return out
}

// keeperState is the part of the keeper's state file the run reads.
type keeperState struct {
	Services       serviceProcs `json:"services"`
	WardenVersions struct {
		KnownGood struct {
			Version string `json:"version"`
		} `json:"known_good"`
		Bad []string `json:"bad"`
	} `json:"warden_versions"`
	KeeperTrial *struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
	} `json:"keeper_trial"`
}

// serviceProcs are the running services of the entry and the folders by their
// short names: a list in the present form, where an extension's service can have
// a folder's name, an object in that of versions before 0.5.0.
type serviceProcs map[string]serviceProc

type serviceProc struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	PID  int    `json:"pid"`
}

func (s *serviceProcs) UnmarshalJSON(b []byte) error {
	var list []serviceProc
	if json.Unmarshal(b, &list) != nil {
		return json.Unmarshal(b, (*map[string]serviceProc)(s))
	}
	*s = serviceProcs{}
	for _, p := range list {
		if p.Kind == "entry" || p.Kind == "folder" {
			(*s)[p.Name] = p
		}
	}
	return nil
}

// keeperStateFile is the file in which the keeper of the version that
// bin/nestbox names keeps its state.
func (l *live) keeperStateFile() string {
	if link, err := os.Readlink(l.p.Bin); err == nil && newer("0.5.0", filepath.Base(filepath.Dir(link))) {
		return l.p.KeeperState
	}
	return l.p.KeeperFile
}

func (l *live) readKeeperState() (keeperState, error) {
	var st keeperState
	b, err := os.ReadFile(l.keeperStateFile())
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	return st, err
}

// describe is how far the update is, for the capture.
func (st keeperState) describe() string {
	s := "known-good warden " + orNone(st.WardenVersions.KnownGood.Version)
	if t := st.KeeperTrial; t != nil {
		s += fmt.Sprintf(", keeper %s on trial, healthy %v", t.Version, t.Stable)
	}
	return s
}

// addTrial writes the trial of version, started by script, into the state
// file, as the keeper does when a warden asks for it. Every other member stays.
func addTrial(state []byte, script, version string) ([]byte, error) {
	var st map[string]json.RawMessage
	if err := json.Unmarshal(state, &st); err != nil {
		return nil, err
	}
	var versions map[string]json.RawMessage
	if err := json.Unmarshal(st["warden_versions"], &versions); err != nil {
		return nil, fmt.Errorf("warden_versions: %w", err)
	}
	if len(versions["known_good"]) == 0 {
		return nil, errors.New("it names no known-good warden to go back to")
	}
	versions["trial"], _ = json.Marshal(map[string]any{"exe": script, "version": version, "attempts": 0, "trial_time": trialTime.String()})
	st["warden_versions"], _ = json.Marshal(versions)
	return json.MarshalIndent(st, "", "  ")
}

// scriptText is the program the trial starts: while the go file is not there
// it says nothing, and ends once it is, so that the next start is the new
// warden's own.
func scriptText(goFile, exe string) string {
	return `#!/bin/sh
[ ! -e ` + shellQuote(goFile) + ` ] || exec ` + shellQuote(exe) + ` "$@"
while [ ! -e ` + shellQuote(goFile) + ` ]; do /bin/sleep 1; done
exit 1
`
}

// placeNew puts the build under test where nestbox places a release, and the
// trial into the state of the stopped keeper.
func (l *live) placeNew() []string {
	exe := l.placed(l.newVer)
	b, err := os.ReadFile(l.cfg.Exe)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(exe), 0o755)
	}
	if err == nil {
		err = os.WriteFile(exe, b, 0o755)
	}
	if err != nil {
		return []string{"placing the build under test: " + err.Error()}
	}
	l.printf("copied %s to %s\n", l.cfg.Exe, exe)
	// Run once, as nestbox does: the system checks a new file at its first
	// start, which would take from the trial's time.
	v, out := l.versionOf(exe)
	if v.Version != l.newVer {
		out = append(out, fmt.Sprintf("the copy is %s, not %s", orNone(v.Version), l.newVer))
	}
	if len(out) > 0 {
		return out
	}
	script := l.startScript(l.newVer)
	if err := os.WriteFile(script, []byte(scriptText(l.goFile(l.newVer), exe)), 0o700); err != nil {
		return []string{"writing the trial's program: " + err.Error()}
	}
	file := l.keeperStateFile()
	state, err := os.ReadFile(file)
	if err == nil {
		state, err = addTrial(state, script, l.newVer)
	}
	if err == nil {
		err = os.WriteFile(file, append(state, '\n'), 0o600)
	}
	if err != nil {
		return []string{"writing the trial into " + file + ": " + err.Error()}
	}
	l.printf("wrote the trial of %s into %s\n", l.newVer, file)
	return nil
}

// until reads every updatePoll until read says done, up to limit.
func (l *live) until(what string, limit time.Duration, read func() (done bool, seen string)) []string {
	start := l.clk.Now()
	last := ""
	for {
		done, seen := read()
		if seen != last {
			l.printf("after %s: %s\n", l.clk.Now().Sub(start).Round(100*time.Millisecond), seen)
			last = seen
		}
		if done {
			return nil
		}
		if l.clk.Now().Sub(start) >= limit {
			return []string{fmt.Sprintf("%s not within %s; last: %s", what, limit, seen)}
		}
		if l.clk.Sleep(l.context(), updatePoll) != nil {
			return []string{"interrupted while waiting until " + what}
		}
	}
}

func (l *live) startNewWarden() []string {
	ctx := l.context()
	if p := l.stopService(ctx); p != nil {
		return p
	}
	if p := l.placeNew(); p != nil {
		return p
	}
	if p := l.startService(ctx); p != nil {
		return p
	}
	if p := l.until("the older keeper has started the services", servicesWait, func() (bool, string) {
		st, err := l.readKeeperState()
		if err != nil {
			return false, err.Error()
		}
		e, w := st.Services[entryName].PID, st.Services[workName].PID
		return e > 0 && w > 0, fmt.Sprintf("the service of %s runs: %v, of %s: %v", entryName, e > 0, workName, w > 0)
	}); p != nil {
		return p
	}
	if err := os.WriteFile(l.goFile(l.newVer), nil, 0o600); err != nil {
		return []string{err.Error()}
	}

	missing := map[string]bool{}
	if p := l.until("the new warden answers", wardenWait, func() (bool, string) {
		runs, _, seen := l.services(missing)
		return runs == l.newVer, seen
	}); p != nil {
		return p
	}
	out := l.foldersListed()
	r, p := l.call(false, "status", "--json")
	out = append(out, p...)
	if _, form, ok := olderStatus(r.Stdout); ok {
		l.printf("the older command shows the new warden's status in its own form, schema %d\n", form)
	}
	p = l.until("every service runs "+l.newVer, l.cfg.OnlineWait+specWait, func() (bool, string) {
		runs, moved, seen := l.services(missing)
		return runs == l.newVer && moved, seen
	})
	out = append(out, p...)
	for short := range missing {
		out = append(out, "the older command did not list "+short+" in every answer of the new warden")
	}
	if len(p) > 0 {
		return out
	}
	d, _, _ := l.status(ctx)
	for _, short := range []string{entryName, workName} {
		if _, why := d.lastRestart(short); why != updateReason {
			out = append(out, fmt.Sprintf("the last restart of %s is %s, not %s", short, orNone(why), updateReason))
		}
	}
	return out
}

// services reads which version the warden is, and whether the two folders are
// online with no service of another one. missing gathers the folders an answer
// left out.
func (l *live) services(missing map[string]bool) (runs string, moved bool, seen string) {
	d, _, ok := l.status(l.context())
	if !ok {
		return "", false, "no warden answers"
	}
	for _, short := range unlisted(d.Folders) {
		missing[short] = true
	}
	moved, seen = true, "warden "+d.Version
	for _, short := range []string{entryName, workName} {
		other := d.otherVersion(short)
		state := d.folderState(short)
		moved = moved && other == "" && state == "online"
		seen += fmt.Sprintf("; %s %s", short, orNotListed(state))
		if other != "" {
			seen += ", its service of " + other
		}
	}
	return d.Version, moved, seen
}

// otherVersion is the other nestbox version a folder's service still runs, ""
// for none.
func (d statusDoc) otherVersion(short string) string {
	for _, f := range d.Folders {
		if f["folder"] == short {
			v, _ := f["other_nestbox_version"].(string)
			return v
		}
	}
	return ""
}

func (l *live) finishUpdate() []string {
	r, out := l.call(true, "settings", "set", modeKey, "auto")
	if !ended(r) {
		return out
	}
	out = append(out, l.pollFor("the older command names the switch to "+l.newVer, func() (bool, string) {
		r := l.nestbox(l.context(), false, false, false, "version", "--json")
		var v versionDoc
		_ = json.Unmarshal([]byte(r.Stdout), &v)
		return v.SwitchingTo == l.newVer, orNone(v.Version) + " switching to " + orNone(v.SwitchingTo)
	})...)
	want, missing := l.placed(l.newVer), map[string]bool{}
	p := l.until("bin/nestbox is "+l.newVer, l.cfg.restWait(), func() (bool, string) {
		link, _ := os.Readlink(l.p.Bin)
		if link == want {
			return true, "bin/nestbox is " + l.newVer
		}
		// The warden is away for a moment while the keeper replaces itself.
		l.services(missing)
		st, err := l.readKeeperState()
		if err != nil {
			return false, err.Error()
		}
		if slices.Contains(st.WardenVersions.Bad, l.newVer) {
			return false, l.newVer + " failed its trial and was rolled back"
		}
		return false, st.describe()
	})
	out = append(out, p...)
	for short := range missing {
		out = append(out, "the older command did not list "+short+" in every answer of the new warden")
	}
	if len(p) > 0 {
		return out
	}
	l.older = false
	if st, err := l.readKeeperState(); err != nil {
		out = append(out, "the keeper's state: "+err.Error())
	} else if st.WardenVersions.KnownGood.Version != l.newVer || slices.Contains(st.WardenVersions.Bad, l.newVer) {
		out = append(out, fmt.Sprintf("the keeper's known-good warden is %s, its failed versions %v", orNone(st.WardenVersions.KnownGood.Version), st.WardenVersions.Bad))
	}
	out = append(out, l.waitState(entryName, "online")...)
	return append(out, l.waitState(workName, "online")...)
}

func (l *live) afterUpdate() []string {
	v, out := l.versionOf(l.p.Bin)
	if v.Version != l.newVer || v.SwitchingTo != "" || len(v.OtherIn) > 0 {
		out = append(out, fmt.Sprintf("version --json gives %s, switching to %s, another version in %v; expected %s alone",
			orNone(v.Version), orNone(v.SwitchingTo), v.OtherIn, l.newVer))
	}
	r, p := l.call(false, "status", "--verbose", "--json")
	out = append(out, p...)
	d, err := parseStatus(r.Stdout)
	if err != nil {
		return append(out, "status --verbose --json did not read: "+err.Error())
	}
	if d.Schema != answerSchema || d.Version != l.newVer {
		out = append(out, fmt.Sprintf("status --json has the schema %d and the version %s, not %d and %s", d.Schema, orNone(d.Version), answerSchema, l.newVer))
	}
	for _, short := range []string{entryName, workName} {
		if o := d.otherVersion(short); o != "" {
			out = append(out, "the service of "+short+" still runs "+o)
		}
	}
	out = append(out, l.foldersListed()...)
	out = append(out, l.processesMoved()...)

	for _, k := range keptLists {
		have, p := l.rowKeys(k.args, k.key)
		out = append(out, p...)
		for _, key := range l.kept[join(k.args)] {
			if !slices.Contains(have, key) {
				out = append(out, join(k.args)+" no longer holds "+key)
			}
		}
	}
	out = append(out, l.trialSetting()...)
	out = append(out, l.afterExtensionAdd(Result{})...)
	out = append(out, l.afterNotice(Result{})...)

	out = append(out, d.unexpectedEvents(append(slices.Clone(l.cfg.AllowEvents), l.openBefore...))...)
	r, p = l.call(false, "events", "--all", "--json")
	if out = append(out, p...); ended(r) && strings.Contains(r.Stdout, `"nestbox_rolled_back"`) {
		out = append(out, "events --all --json holds nestbox_rolled_back")
	}
	return out
}

// processesMoved: the keeper and the warden are processes of the new version,
// and none of the older one is left.
func (l *live) processesMoved() []string {
	var out []string
	procs, err := l.procs.Under(l.context(), spellings(l.p.Versions))
	if err != nil {
		return []string{"the processes could not be listed: " + err.Error()}
	}
	for _, role := range []string{"keeper", "warden"} {
		if !slices.ContainsFunc(procs, func(p string) bool {
			return strings.HasSuffix(p, "/"+l.newVer+"/nestbox "+role)
		}) {
			out = append(out, "no "+role+" of "+l.newVer+" runs")
		}
	}
	for _, p := range procs {
		if strings.Contains(p, "/"+l.oldVer+"/") {
			out = append(out, "a process of "+l.oldVer+" still runs: "+p)
		}
	}
	return out
}
