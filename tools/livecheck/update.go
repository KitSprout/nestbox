package main

// An update of a running instance, and the way back and forth. With --from the instance is
// installed with an older nestbox, gets its folder, an extension and a message with it, and
// then takes the build under test by "nestbox update", as a host takes a release: from a
// release site that the run serves itself. After that "nestbox install --version" goes back
// to the older version and forward again. Each time every row stored before is there.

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
)

const modeKey = "update.nestbox"

// oldestFrom is the lowest version that --from takes: the data of one before it is of an
// earlier form, which an update converts, so that there is no way back on the data as it is.
const oldestFrom = "0.5.0"

// hostText is host.toml as the run writes it before install. With --from no version may
// take a release by itself meanwhile.
func (c Config) hostText() string {
	text := fmt.Sprintf("host_name = %q\n", c.HostName)
	if c.From != "" {
		text += "\n[update]\nnestbox = \"off\"\n"
	}
	return text
}

// placed is where a version's executable lies in the instance.
func (l *live) placed(version string) string {
	return filepath.Join(l.p.Versions, version, "nestbox")
}

// updateSteps take the instance from the older version to the build under test, back and
// there again, after install and the add of work, which the older one ran too.
func (l *live) updateSteps() []step {
	bin, both := l.p.Bin, entryName+" and "+workName
	stands := func(version string) []string {
		return []string{
			"check: " + bin + " version --json: " + version + ", nothing switching, no folder on another version; " + bin + " is a link to it",
			"check: " + bin + " status --verbose --json: " + version + "; " + both + " are online; folders lists both",
			"check: ps shows the keeper and the warden of " + version + " and no process of the other one",
			"check: every row kept is there; the extension is there, " + workName + " takes its messages,",
			"  and the inbox of " + workName + " holds " + noticeText + " once",
			"check: no event is open that was not open before, and none says that a version was rolled back",
		}
	}
	moves := func(name, says string, version func(l *live) string, args ...string) step {
		return step{name: name, args: args, terminal: true, long: true, stop: true,
			check: func(l *live, r Result) []string { return l.afterMove(r, says, version(l)) }}
	}
	older, newer := func(l *live) string { return l.oldVer }, func(l *live) string { return l.newVer }
	back, forth := moves("back to the older version", "nestbox is installed. The entry is online", older), moves("and to the new one again", "nestbox is installed. The entry is online", newer)
	back.argsNow = func(l *live) []string { return []string{"install", "--version", l.oldVer} }
	forth.argsNow = func(l *live) []string { return []string{"install", "--version", l.newVer} }
	back.args, forth.args = []string{"install", "--version", "<older>"}, []string{"install", "--version", "<new>"}
	return []step{
		{name: "what the older version holds", action: (*live).olderHolds,
			plan: []string{
				bin + " version --json, status --verbose --json, folders --json",
				"check: it is <older>, and " + both + " are online",
				bin + " changes, inbox and events, each --all --json; sessions --all --limit 0 --json; folders history --json",
				"their rows are kept, to be looked for after each change of version; the inbox holds " + noticeText,
			}},
		{name: "the release site", action: (*live).giveSite, stop: true,
			plan: []string{
				"serve both versions as signed releases on 127.0.0.1, from this process, for the rest of the run",
				"launchctl bootout " + l.cfg.target(l.p.Label) + "; wait until it is not loaded",
				"write " + l.p.Plist + " with the variables that name the site and its key, launchctl bootstrap it, and put install's text back",
				"wait until " + both + " are online again",
			}},
		moves("the update", "nestbox is updated from <older> to <new>.", newer, "update"),
		{name: "after the update", action: func(l *live) []string { return l.standsAt(l.newVer) }, plan: stands("<new>")},
		back,
		{name: "after the way back", action: func(l *live) []string { return l.standsAt(l.oldVer) }, plan: stands("<older>")},
		forth,
		{name: "after the way forth", action: func(l *live) []string { return l.standsAt(l.newVer) }, plan: stands("<new>")},
	}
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

// versionDoc is the part of version --json the run reads.
type versionDoc struct {
	Version string `json:"version"`
	Test    bool   `json:"test"`
	Nestbox *struct {
		Switch *struct {
			To string `json:"to"`
		} `json:"switch"`
		Others []struct {
			Folder string `json:"folder"`
		} `json:"folders_on_other_version"`
	} `json:"nestbox"`
}

// moving says what of the versions is not settled, "" for nothing.
func (d versionDoc) moving() string {
	var out []string
	if n := d.Nestbox; n != nil {
		if n.Switch != nil {
			out = append(out, "a switch to "+n.Switch.To+" is under way")
		}
		for _, o := range n.Others {
			out = append(out, "the service of "+o.Folder+" runs another version")
		}
	}
	return strings.Join(out, ", ")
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

// testBuild is how an executable that --from can be used with is built.
const testBuild = `-ldflags "-X nestbox/internal/app.version=X.Y.Z -X nestbox/internal/app.testBuild=1"`

// versionsStep reads which versions the two executables are, before install.
func (l *live) versionsStep() step {
	return step{name: "the two versions", stop: true, action: (*live).readVersions,
		plan: []string{
			l.cfg.From + " version --json",
			l.cfg.Exe + " version --json",
			"check: both are builds for tests of a release version, X.Y.Z, from " + oldestFrom + " on, and the second is above the first (each is built with",
			"  " + testBuild + ")",
		}}
}

func (l *live) readVersions() []string {
	from, out := l.versionOf(l.cfg.From)
	to, p := l.versionOf(l.cfg.Exe)
	if out = append(out, p...); len(out) > 0 {
		return out
	}
	for _, v := range []versionDoc{from, to} {
		if !releaseForm.MatchString(v.Version) || !v.Test {
			out = append(out, fmt.Sprintf("the version %q is not a build for tests of the form X.Y.Z; it is built with %s", v.Version, testBuild))
		}
	}
	if len(out) == 0 && newer(oldestFrom, from.Version) {
		out = append(out, fmt.Sprintf("--from takes a version from %s on, not %s", oldestFrom, from.Version))
	}
	if len(out) == 0 && !newer(to.Version, from.Version) {
		out = append(out, fmt.Sprintf("the build under test is %s, not above %s", to.Version, from.Version))
	}
	l.oldVer, l.newVer = from.Version, to.Version
	return out
}

// --- what it held

// listRows are the rows of a list's JSON.
func listRows(s string) ([]map[string]any, error) {
	var d struct {
		Rows *[]map[string]any `json:"rows"`
	}
	if err := json.Unmarshal([]byte(s), &d); err != nil {
		return nil, err
	}
	if d.Rows == nil {
		return nil, errors.New("it holds no list")
	}
	return *d.Rows, nil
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

// foldersListed asks for the folders both ways.
func (l *live) foldersListed() []string {
	r, out := l.call(false, "folders", "--json")
	if ended(r) {
		rows, err := listRows(r.Stdout)
		if err != nil {
			out = append(out, "folders --json did not read: "+err.Error())
		}
		for _, short := range []string{entryName, workName} {
			if err == nil && !slices.ContainsFunc(rows, func(f map[string]any) bool { return f["folder"] == short }) {
				out = append(out, "folders --json does not list "+short)
			}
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
	out := l.isAt(l.oldVer)
	d, _, ok := l.status(l.context())
	if !ok {
		return append(out, "status --verbose --json did not answer")
	}
	for _, short := range []string{entryName, workName} {
		if st := d.folderState(short); st != "online" {
			out = append(out, short+" is "+orNotListed(st)+", not online")
		}
	}
	for _, e := range d.Events {
		l.openBefore = append(l.openBefore, e.Code)
	}
	out = append(out, l.foldersListed()...)
	l.kept = map[string][]string{}
	for _, k := range keptLists {
		keys, p := l.rowKeys(k.args, k.key)
		out = append(out, p...)
		l.kept[join(k.args)] = keys
		l.printf("%s: %d rows kept\n", join(k.args), len(keys))
	}
	return append(out, l.afterNotice(Result{})...)
}

// giveSite serves both versions and starts the instance's system service anew, once, with
// the variables that name the site. The definition file is install's own again at once:
// the keeper has what it was started with, and hands it to the one that follows it.
func (l *live) giveSite() []string {
	s, err := startSite(map[string]string{l.oldVer: l.cfg.From, l.newVer: l.cfg.Exe}, l.oldVer)
	if err != nil {
		return []string{"the release site: " + err.Error()}
	}
	l.site = s
	l.printf("the release site is %s\n", s.url)
	ctx := l.context()
	if p := l.stopService(ctx); p != nil {
		return p
	}
	was, err := os.ReadFile(l.p.Plist)
	if err != nil {
		return []string{err.Error()}
	}
	with, err := withVariables(string(was), s.variables())
	if err != nil {
		return []string{err.Error()}
	}
	if err := os.WriteFile(l.p.Plist, []byte(with), 0o644); err != nil {
		return []string{err.Error()}
	}
	out := l.startService(ctx)
	if err := os.WriteFile(l.p.Plist, was, 0o644); err != nil {
		out = append(out, "the definition file could not be put back: "+err.Error())
	}
	if len(out) > 0 {
		return out
	}
	return append(l.waitState(entryName, "online"), l.waitState(workName, "online")...)
}

// afterMove: the command says that the version is in place, and no service is waited for
// any more once it has ended.
func (l *live) afterMove(r Result, says, version string) []string {
	var out []string
	says = strings.NewReplacer("<older>", l.oldVer, "<new>", l.newVer).Replace(says)
	if said := strings.Join(strings.Fields(stripEscapes(r.Stdout)), " "); !strings.Contains(said, says) {
		out = append(out, fmt.Sprintf("it does not say %q", says))
	}
	if r.Answered > 0 {
		out = append(out, "it asked a question, though both versions read the data")
	}
	out = append(out, l.waitState(entryName, "online")...)
	return append(append(out, l.waitState(workName, "online")...), l.isAt(version)...)
}

// isAt: bin/nestbox is the version, and nothing is on its way.
func (l *live) isAt(version string) []string {
	v, out := l.versionOf(l.p.Bin)
	if m := v.moving(); v.Version != version || m != "" {
		out = append(out, fmt.Sprintf("version --json gives %s, not %s alone: %s", orNone(v.Version), version, orNone(m)))
	}
	return out
}

// standsAt: everything runs the version, and all that was there before it is.
func (l *live) standsAt(version string) []string {
	out := l.isAt(version)
	if link, _ := os.Readlink(l.p.Bin); link != l.placed(version) {
		out = append(out, "bin/nestbox is a link to "+orNone(link)+", not to "+l.placed(version))
	}
	r, p := l.call(false, "status", "--verbose", "--json")
	out = append(out, p...)
	d, err := parseStatus(r.Stdout)
	if err != nil {
		return append(out, "status --verbose --json did not read: "+err.Error())
	}
	if d.Schema != answerSchema || d.Version != version {
		out = append(out, fmt.Sprintf("status --json has the schema %d and the version %s, not %d and %s", d.Schema, orNone(d.Version), answerSchema, version))
	}
	out = append(out, l.foldersListed()...)
	out = append(out, l.processesAt(version)...)

	for _, k := range keptLists {
		have, p := l.rowKeys(k.args, k.key)
		out = append(out, p...)
		for _, key := range l.kept[join(k.args)] {
			if !slices.Contains(have, key) {
				out = append(out, join(k.args)+" no longer holds "+key)
			}
		}
	}
	out = append(out, l.afterExtensionAdd(Result{})...)
	out = append(out, l.afterNotice(Result{})...)

	out = append(out, d.unexpectedEvents(append(slices.Clone(l.cfg.AllowEvents), l.openBefore...))...)
	r, p = l.call(false, "events", "--all", "--json")
	if out = append(out, p...); ended(r) && strings.Contains(r.Stdout, `"nestbox_rolled_back"`) {
		out = append(out, "events --all --json holds nestbox_rolled_back")
	}
	return out
}

// processesAt: the keeper and the warden are processes of the version, and none of the
// other one is left.
func (l *live) processesAt(version string) []string {
	var out []string
	procs, err := l.procs.Under(l.context(), spellings(l.p.Versions))
	if err != nil {
		return []string{"the processes could not be listed: " + err.Error()}
	}
	other := l.oldVer
	if version == other {
		other = l.newVer
	}
	for _, role := range []string{"keeper", "warden"} {
		if !slices.ContainsFunc(procs, func(p string) bool {
			return strings.HasSuffix(p, "/"+version+"/nestbox "+role)
		}) {
			out = append(out, "no "+role+" of "+version+" runs")
		}
	}
	for _, p := range procs {
		if strings.Contains(p, "/"+other+"/") {
			out = append(out, "a process of "+other+" still runs: "+p)
		}
	}
	return out
}

// --- without --from

// updateStep asks the instance for an update as it is: it follows the command to its end.
// The build is above every published release or has no release key, so nestbox stays; a
// Claude Code that came out since install is taken.
func (l *live) updateStep() step {
	return step{name: "an update with nothing newer", args: []string{"update"}, terminal: true, long: true,
		check: func(l *live, r Result) []string {
			var out []string
			if said := strings.Join(strings.Fields(stripEscapes(r.Stdout)), " "); !strings.Contains(said, "Claude Code") || strings.Contains(said, "nestbox is updated from") {
				out = append(out, "it does not say how Claude Code stands, or updated nestbox: "+oneLine(said, 300))
			}
			out = append(out, l.waitState(entryName, "online")...)
			return append(out, l.waitState(workName, "online")...)
		}}
}
