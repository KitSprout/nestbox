package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// live is one run.
type live struct {
	cfg   Config
	p     Paths
	run   Runner
	ld    Launchd
	procs Processes
	clk   Clock
	out   io.Writer // the capture
	tell  io.Writer // progress for the person

	environ []string // the environment the run was started with
	before  OwnerState
	// What the run itself started, so the clean-up acts on nothing else.
	madeRoot, installStarted bool
	failed                   []string
	// skip is why the current step could not look at what it is for, though nothing is
	// wrong; notLooked are those steps, with why.
	skip      string
	notLooked []string

	// ctx is the run's context, for the waits of the steps.
	ctx context.Context
	// halt ends the steps after the current one whatever its kind: a turn
	// that did not end may still be under way.
	halt bool
	// entrySession is the address of the entry's session the turn steps
	// use; pingID the message the third turn sent.
	entrySession, pingID string
	// since is the time of the current turn's baseline: a turn of its
	// folder after it counts, given before the pause or after it.
	since time.Time
	// bases are the folders' session lists the turns are counted from: read
	// at the start of the turn steps, and again from the list that showed a
	// folder's turn ended.
	bases map[string]baseline
	// giveTurn, when set, gives the turn itself; a test sets it. In a run
	// the prompt is given by whoever runs the tool.
	giveTurn func(turn int)
	// openMail, when set, opens a session of the mail folder; a test sets it. In a run
	// whoever runs the tool does, in the Claude app.
	openMail func()
	// lastRestart is the work folder's last restart before the one ordered now, as
	// the status gives it; "" for none.
	lastRestart string
	// workSession is the address of the work folder's session of turn 4,
	// which sends to the mail folder in turn 5; mailID that message.
	workSession, mailID string
	// expireAt is the expiring folder's expiry as the folder list gave it
	// after its add; expireAdded when the add ended.
	expireAt, expireAdded time.Time
	// probeRel is the name the backup gave the probe file under its run.
	probeRel string
	// oldVer and newVer are the two versions of a run with --from, site the release site
	// that serves them, openBefore the events open before the update and kept the rows, by
	// list.
	site           *releaseSite
	oldVer, newVer string
	openBefore     []string
	kept           map[string][]string
	// rc gathers the Remote Control sessions and environments the run made.
	rc rcRecord
}

// context is the run's context, or a background one outside Run.
func (l *live) context() context.Context {
	if l.ctx == nil {
		return context.Background()
	}
	return l.ctx
}

// failf records a failed check.
func (l *live) failf(format string, a ...any) {
	l.failed = append(l.failed, fmt.Sprintf(format, a...))
}

func (l *live) printf(format string, a ...any) { fmt.Fprintf(l.out, format, a...) }

// env is the environment of every nestbox call: the run's own, without any
// NESTBOX_ variable or Claude Code session variable (they, AI_AGENT among
// them, make nestbox print plain text for an assistant), with the
// instance's data home and, on a terminal, its width.
func (l *live) env(terminal bool) []string {
	var out []string
	for _, kv := range l.environ {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "NESTBOX_") || name == "CLAUDECODE" || strings.HasPrefix(name, "CLAUDE_CODE_") ||
			name == "AI_AGENT" || name == "COLUMNS" {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, dataHomeVar+"="+l.p.DataHome)
	if l.site != nil {
		out = append(out, l.site.variables()...)
	}
	if terminal {
		out = append(out, fmt.Sprintf("COLUMNS=%d", l.cfg.Columns))
	}
	return out
}

// exe is the nestbox the step runs: for the first install the executable
// under test, or the older one of --from; the installed copy for everything
// after.
func (l *live) exe(first bool) string {
	switch {
	case first && l.cfg.From != "":
		return l.cfg.From
	case first:
		return l.cfg.Exe
	}
	return l.p.Bin
}

// commandLine is a nestbox call as the capture writes it.
func (l *live) commandLine(s step) string { return l.lineOf(l.exe(s.first), s) }

// lineOf is commandLine for a named executable.
func (l *live) lineOf(exe string, s step) string {
	line := dataHomeVar + "=" + l.p.DataHome + " " + exe + " " + join(s.args)
	if s.terminal {
		line += fmt.Sprintf("  [terminal, %d columns, yes typed at each [y/N]]", l.cfg.Columns)
	}
	if len(s.menu) > 0 {
		line += "  [in its menu: " + choices(s.menu) + "]"
	}
	return line
}

// nestbox runs one nestbox call, detached, and returns its result.
func (l *live) nestbox(ctx context.Context, first, terminal, long bool, args ...string) Result {
	return l.runExe(ctx, l.exe(first), step{args: args, terminal: terminal, long: long})
}

// runExe runs a step's command with the executable exe, its choices made in
// the menu it shows.
func (l *live) runExe(ctx context.Context, exe string, s step) Result {
	wait := l.cfg.StepWait
	if s.long {
		wait = l.cfg.InstallWait
	}
	return l.run.Run(ctx, Cmd{Args: append([]string{exe}, s.args...), Env: l.env(s.terminal), Dir: l.p.Root,
		Terminal: s.terminal, Detached: true, Columns: l.cfg.Columns, Timeout: wait, Menu: s.menu})
}

// accountLine is the line of nestbox login that says whose the login is; email
// is an address anywhere.
var (
	accountLine = regexp.MustCompile(`(?m)^(Account: +)\S.*$`)
	email       = regexp.MustCompile(`[^\s"'<>()\[\],;:]+@[^\s"'<>()\[\],;:]+\.[^\s"'<>()\[\],;:]+`)
)

// record writes a command's run into the capture.
func (l *live) record(line string, r Result) {
	l.printf("$ %s\n", line)
	l.printf("started %s, took %s, exit %d", r.Started.Format("2006-01-02 15:04:05 -0700"), r.Took.Round(time.Millisecond), r.Code)
	if r.Answered > 0 {
		l.printf(", %d yes typed", r.Answered)
	}
	if r.Problem != "" {
		l.printf(", %s", r.Problem)
	}
	l.printf("\n")
	body := func(prefix, s string) {
		s = strings.TrimRight(stripEscapes(s), "\n")
		// The login is the real one, and a capture may be handed on.
		s = email.ReplaceAllString(accountLine.ReplaceAllString(s, "$1<left out>"), "<email>")
		if s == "" {
			return
		}
		for _, ln := range strings.Split(s, "\n") {
			l.printf("%s%s\n", prefix, ln)
		}
	}
	body("1> ", r.Stdout)
	body("2> ", r.Stderr)
}

// checked writes the checks of a step and keeps the failures.
func (l *live) checked(name string, problems []string) bool {
	skip := l.skip
	l.skip = ""
	if len(problems) == 0 && skip != "" {
		l.printf("not looked at: %s\n\n", skip)
		fmt.Fprintf(l.tell, "----  %s: not looked at\n", name)
		l.notLooked = append(l.notLooked, name+": "+skip)
		return true
	}
	if len(problems) == 0 {
		l.printf("checks: all passed\n\n")
		fmt.Fprintf(l.tell, "ok    %s\n", name)
		return true
	}
	for _, p := range problems {
		l.printf("FAIL: %s\n", p)
		l.failf("%s: %s", name, p)
	}
	l.printf("\n")
	fmt.Fprintf(l.tell, "FAIL  %s (%d)\n", name, len(problems))
	return false
}

// Run carries out the whole run and returns the tool's exit code: 0 every
// check passed, 1 a check failed, 2 a pre-check refused the run.
func (l *live) Run(ctx context.Context) int {
	l.ctx = ctx
	defer func() {
		if l.site != nil {
			l.site.close()
		}
	}()
	l.printf("nestbox live check, %s\n\n", l.clk.Now().Format("2006-01-02 15:04:05 -0700"))
	for _, d := range l.cfg.describe(l.p) {
		l.printf("%s\n", d)
	}
	l.before = snapshotOwner(ctx, l.cfg, l.p, l.ld)
	l.printf("\n== the owner's state before\n")
	for _, d := range l.before.describe() {
		l.printf("%s\n", d)
	}
	l.printf("\n== pre-checks\n")
	refused := l.precheck(ctx)
	if !l.checked("pre-checks", refused) {
		l.cleanUp(ctx)
		l.summary()
		return 2
	}
	if problems := l.prepare(); !l.checked("prepare", problems) {
		l.cleanUp(ctx)
		l.summary()
		return 1
	}
	for _, s := range l.steps() {
		if ctx.Err() != nil {
			l.failf("the run was interrupted before %s", s.name)
			break
		}
		if !l.doStep(ctx, s) && (s.stop || l.halt) {
			l.printf("the run's steps end here; the clean-up runs\n\n")
			break
		}
	}
	l.cleanUp(context.WithoutCancel(ctx))
	l.summary()
	if len(l.failed) > 0 {
		return 1
	}
	return 0
}

// doStep runs one step and its checks.
func (l *live) doStep(ctx context.Context, s step) bool {
	l.printf("== %s\n", s.name)
	if s.action != nil {
		for _, ln := range s.plan {
			l.printf("# %s\n", ln)
		}
		return l.checked(s.name, s.action(l))
	}
	if s.name == "install" {
		l.installStarted = true
	}
	if s.before != nil {
		if problems := s.before(l); problems != nil {
			return l.checked(s.name, problems)
		}
	}
	if s.argsNow != nil {
		s.args = s.argsNow(l)
	}
	r := l.runExe(ctx, l.exe(s.first), s)
	l.record(l.commandLine(s), r)
	problems := l.outputProblems(r, s.terminal, 0)
	if s.check != nil && r.Problem == "" && r.Code == 0 {
		problems = append(problems, s.check(l, r)...)
	}
	return l.checked(s.name, problems)
}

// outputProblems are the checks every nestbox call gets: its exit code, the
// banned words and the layout of its form.
func (l *live) outputProblems(r Result, terminal bool, want int) []string {
	var p []string
	p = append(p, exitProblem(r, want)...)
	p = append(p, wordProblems("standard output", r.Stdout)...)
	p = append(p, wordProblems("standard error", r.Stderr)...)
	p = append(p, widthProblems("standard output", r.Stdout, terminal, l.cfg.Columns)...)
	p = append(p, widthProblems("standard error", r.Stderr, false, l.cfg.Columns)...)
	return p
}

// precheck refuses the run unless it is kept apart from the owner's install.
func (l *live) precheck(ctx context.Context) []string {
	var out []string
	c, p := l.cfg, l.p
	out = append(out, exeProblem("the executable under test", c.Exe)...)
	if c.From != "" {
		out = append(out, exeProblem("the older executable", c.From)...)
	}
	if realPath(c.Home) != realPath(c.AccountHome) {
		out = append(out, fmt.Sprintf("HOME %s is not the account's home %s; the run uses the owner's real home", c.Home, c.AccountHome))
	}
	root := realPath(p.Root)
	if !filepath.IsAbs(p.Root) || !(within(root, "/private/tmp") || within(root, "/tmp")) {
		out = append(out, "the run folder "+p.Root+" is not under /tmp")
	}
	if !safeRoot(p.Root) {
		out = append(out, "the run folder "+p.Root+" is not of the form /tmp/nblive-<letters and digits>")
	}
	if _, err := os.Lstat(p.Root); err == nil {
		out = append(out, "the run folder "+p.Root+" exists already; the run makes a new one")
	}
	data, def := realPath(p.Data), realPath(p.DefaultData)
	if data == def || within(data, def) || within(def, data) {
		out = append(out, fmt.Sprintf("%s resolves to %s, the account's default data location or beside it", dataHomeVar, data))
	}
	if p.Label == defaultKeeperLabel || !ownLabel.MatchString(p.Label) {
		out = append(out, "the system service name worked out for the data location is "+p.Label+", not one of an install of its own")
	}
	if n := len(p.Socket); n > socketMax {
		out = append(out, fmt.Sprintf("the warden's socket path is %d bytes, over the limit of %d", n, socketMax))
	}
	if _, loaded, err := l.ld.Print(ctx, c.target(p.Label)); err != nil {
		out = append(out, "launchctl print of "+p.Label+" failed: "+err.Error())
	} else if loaded {
		out = append(out, "a system service named "+p.Label+" is loaded already")
	}
	if _, err := os.Lstat(p.Plist); err == nil {
		out = append(out, p.Plist+" exists already")
	}
	for _, kv := range l.environ {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			out = append(out, "CLAUDE_CONFIG_DIR is set; the run compares and cleans ~/.claude.json only, so it runs without it")
		}
	}
	if l.before.Shortcut == "absent" {
		out = append(out, "~/.local/bin/nestbox is not there, so install would link it to the instance; the run needs it taken")
	}
	if !l.before.running() {
		out = append(out, "the owner's system service "+defaultKeeperLabel+" is not loaded and running: "+l.before.service())
	}
	if l.before.GlobalErr != "" {
		out = append(out, "~/.claude.json cannot be read, so the run could not compare it: "+l.before.GlobalErr)
	}
	for _, k := range l.runKeys() {
		if _, ok := l.before.Global.Trust[k]; ok {
			out = append(out, "~/.claude.json already has a key under projects for the run's folder "+k)
		}
	}
	if !validHost.MatchString(c.HostName) {
		out = append(out, fmt.Sprintf("the host name %q is not lower-case letters, digits and hyphens", c.HostName))
	}
	if abs, _ := filepath.Abs(c.Capture); realPath(abs) == root || within(realPath(abs), root) {
		out = append(out, "the capture file is inside the run folder, which the clean-up removes")
	}
	return out
}

func exeProblem(what, path string) []string {
	if fi, err := os.Stat(path); !filepath.IsAbs(path) || err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return []string{fmt.Sprintf("%s %q is not an executable file given by its full path", what, path)}
	}
	return nil
}

var validHost = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// runKeys are the trust keys the run's folders may get, every spelling.
func (l *live) runKeys() []string {
	var out []string
	for _, d := range []string{l.p.Entry, l.p.Work, l.p.Mail, l.p.Expire, l.p.Root} {
		out = append(out, spellings(d)...)
	}
	return out
}

// prepare makes the run's folders and writes the host name before install.
func (l *live) prepare() []string {
	l.printf("== prepare\n")
	if err := os.Mkdir(l.p.Root, 0o700); err != nil {
		return []string{"making the run folder: " + err.Error()}
	}
	l.madeRoot = true
	for _, d := range l.madeDirs() {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return []string{"making " + d + ": " + err.Error()}
		}
		l.printf("made %s\n", d)
	}
	text := l.cfg.hostText()
	if err := os.WriteFile(l.p.HostTOML, []byte(text), 0o600); err != nil {
		return []string{"writing " + l.p.HostTOML + ": " + err.Error()}
	}
	l.printf("wrote %s: %s", l.p.HostTOML, text)
	return append(l.writeFolderFiles(), l.writeExtension()...)
}

// madeDirs are the folders the run makes before install.
func (l *live) madeDirs() []string {
	p := l.p
	d := []string{p.DataHome, filepath.Dir(p.HostTOML), p.Work, p.Expire, p.Backup, p.Memory, p.IO, p.Ext, p.Items}
	if l.cfg.Turns {
		d = append(d, p.Mail)
	}
	return d
}

// status reads status --verbose --json; ok is false when it did not answer.
func (l *live) status(ctx context.Context) (statusDoc, Result, bool) {
	r := l.nestbox(ctx, false, false, false, "status", "--verbose", "--json")
	if r.Problem != "" || r.Code != 0 {
		return statusDoc{}, r, false
	}
	d, err := parseStatus(r.Stdout)
	return d, r, err == nil
}

// waitState waits until the folder's state is want ("": it is not listed)
// within the online wait.
func (l *live) waitState(short, want string) []string {
	ctx := context.Background()
	start := l.clk.Now()
	last := "no answer"
	for {
		d, r, ok := l.status(ctx)
		if ok {
			last = d.folderState(short)
			if last == want {
				l.printf("%s was %s after %s\n", short, orNotListed(want), l.clk.Now().Sub(start).Round(time.Second))
				return nil
			}
		} else if r.Problem != "" {
			last = "no answer: " + r.Problem
		}
		if l.clk.Now().Sub(start) >= l.cfg.OnlineWait {
			return []string{fmt.Sprintf("%s was not %s within %s; last %s", short, orNotListed(want), l.cfg.OnlineWait, orNotListed(last))}
		}
		if l.clk.Sleep(ctx, statusPoll) != nil {
			return []string{"interrupted while waiting for " + short}
		}
	}
}

func orNotListed(s string) string {
	if s == "" {
		return "not listed"
	}
	return s
}

// afterInstall: the entry is online, the status names the instance's own
// system service and host, and launchd has the definition loaded.
func (l *live) afterInstall(r Result) []string {
	var out []string
	if !strings.Contains(stripEscapes(r.Stdout), "nestbox is installed") {
		out = append(out, "install did not say nestbox is installed")
	}
	if w := l.waitState(entryName, "online"); w != nil {
		return append(out, w...)
	}
	d, _, ok := l.status(context.Background())
	switch {
	case !ok:
		out = append(out, "status --json did not answer after install")
	default:
		if d.SystemService.Name != l.p.Label {
			out = append(out, fmt.Sprintf("the status names the system service %q, not %s", d.SystemService.Name, l.p.Label))
		}
		if d.Host != l.cfg.HostName {
			out = append(out, fmt.Sprintf("the status names the host %q, not %s", d.Host, l.cfg.HostName))
		}
	}
	if _, err := os.Stat(l.p.Plist); err != nil {
		out = append(out, "the definition file "+l.p.Plist+" is not there")
	}
	if _, loaded, _ := l.ld.Print(context.Background(), l.cfg.target(l.p.Label)); !loaded {
		out = append(out, l.p.Label+" is not loaded")
	}
	if _, err := os.Stat(l.p.Bin); err != nil {
		out = append(out, "the installed copy "+l.p.Bin+" is not there")
	}
	return out
}

// afterRestart: the folder's new process is online and no open event the run did
// not cause is shown.
func (l *live) afterRestart(Result) []string {
	if w := l.restarted(); w != nil {
		return w
	}
	d, _, ok := l.status(context.Background())
	if !ok {
		return []string{"status --json did not answer after the restart"}
	}
	return d.unexpectedEvents(l.cfg.AllowEvents)
}

// afterRerun: install again says it is installed and the folders are online.
func (l *live) afterRerun(r Result) []string {
	var out []string
	if s := stripEscapes(r.Stdout); !strings.Contains(s, "nestbox is already installed") && !strings.Contains(s, "nestbox is installed") {
		out = append(out, "install again did not say nestbox is installed")
	}
	out = append(out, l.waitState(entryName, "online")...)
	return append(out, l.waitState(workName, "online")...)
}

// stopAndStart stops the instance's system service and starts it again
// from its definition, the data location kept.
func (l *live) stopAndStart() []string {
	ctx := context.Background()
	if p := l.stopService(ctx); p != nil {
		return p
	}
	if p := l.startService(ctx); p != nil {
		return p
	}
	var out []string
	out = append(out, l.waitState(entryName, "online")...)
	out = append(out, l.waitState(workName, "online")...)
	if now := snapshotOwner(ctx, l.cfg, l.p, l.ld); !now.running() || now.ServicePID != l.before.ServicePID {
		out = append(out, "the owner's system service changed: before "+l.before.service()+", now "+now.service())
	}
	return out
}

// stopService boots the instance's system service out and waits until it is
// gone; its definition stays.
func (l *live) stopService(ctx context.Context) []string {
	target := l.cfg.target(l.p.Label)
	if err := l.ld.Bootout(ctx, target); err != nil {
		return []string{err.Error()}
	}
	l.printf("launchctl bootout %s: done\n", target)
	if !l.waitLoaded(ctx, false, bootoutWait) {
		return []string{fmt.Sprintf("%s was still loaded %s after bootout", l.p.Label, bootoutWait)}
	}
	if _, err := os.Stat(l.p.Plist); err != nil {
		return []string{"the definition file is gone after bootout"}
	}
	return nil
}

// startService starts it again from its definition.
func (l *live) startService(ctx context.Context) []string {
	if err := l.ld.Bootstrap(ctx, l.cfg.domain(), l.p.Plist); err != nil {
		return []string{err.Error()}
	}
	l.printf("launchctl bootstrap %s %s: done\n", l.cfg.domain(), l.p.Plist)
	if !l.waitLoaded(ctx, true, bootstrapWait) {
		return []string{fmt.Sprintf("%s was not loaded %s after bootstrap", l.p.Label, bootstrapWait)}
	}
	return nil
}

// The waits on launchd. launchd keeps a booted-out service, printed as
// loaded, until the keeper has stopped its services (it waits up to 15
// seconds for them) or launchd's own ExitTimeOut of 30 seconds kills it.
const (
	bootoutWait   = 45 * time.Second
	bootstrapWait = 30 * time.Second
	// uninstallSettle is how long after uninstall the run looks again for
	// anything of the instance coming back.
	uninstallSettle = 10 * time.Second
)

// waitLoaded waits up to limit for the instance's service to be (or not be)
// loaded.
func (l *live) waitLoaded(ctx context.Context, want bool, limit time.Duration) bool {
	start := l.clk.Now()
	for {
		if _, loaded, err := l.ld.Print(ctx, l.cfg.target(l.p.Label)); err == nil && loaded == want {
			return true
		}
		if l.clk.Now().Sub(start) >= limit || l.clk.Sleep(ctx, time.Second) != nil {
			return false
		}
	}
}

// afterUninstall: the data location, the entry, the definition file and
// the loaded service are gone.
func (l *live) afterUninstall(r Result) []string {
	var out []string
	if !strings.Contains(stripEscapes(r.Stdout), "nestbox and its data are deleted") {
		out = append(out, "uninstall did not say nestbox and its data are deleted")
	}
	return append(out, l.instanceLeft()...)
}

// settledAfterUninstall looks again, uninstallSettle after uninstall: the
// data location, the entry folder and the definition file are still gone,
// the service is not loaded and no process runs from the run folder. A
// service still stopping when uninstall returned writes into the data
// location again.
func (l *live) settledAfterUninstall() []string {
	ctx := context.Background()
	if l.clk.Sleep(ctx, uninstallSettle) != nil {
		return []string{"interrupted while waiting after uninstall"}
	}
	var out []string
	procs, err := l.procs.Under(ctx, spellings(l.p.Root))
	if err != nil {
		out = append(out, "the processes could not be listed: "+err.Error())
	}
	for _, p := range procs {
		out = append(out, "a process of the instance still runs: "+p)
	}
	for _, f := range []string{l.p.Data, l.p.Plist} {
		if _, err := os.Lstat(f); err == nil {
			out = append(out, f+" is there again")
		}
	}
	out = append(out, l.entryLeft("is there again")...)
	if _, loaded, err := l.ld.Print(ctx, l.cfg.target(l.p.Label)); err != nil {
		out = append(out, "launchctl print of "+l.p.Label+" failed: "+err.Error())
	} else if loaded {
		out = append(out, l.p.Label+" is loaded")
	}
	return out
}

// instanceLeft lists what is left of the instance itself.
func (l *live) instanceLeft() []string {
	var out []string
	for _, f := range []string{l.p.Data, l.p.Plist} {
		if _, err := os.Lstat(f); err == nil {
			out = append(out, f+" is still there")
		}
	}
	out = append(out, l.entryLeft("is still there")...)
	if _, loaded, err := l.ld.Print(context.Background(), l.cfg.target(l.p.Label)); err != nil {
		out = append(out, "launchctl print of "+l.p.Label+" failed: "+err.Error())
	} else if loaded {
		out = append(out, l.p.Label+" is still loaded")
	}
	return out
}

// cleanUp removes what the run made, by its own names only, whether the
// steps passed or not, and says what is left.
func (l *live) cleanUp(ctx context.Context) {
	l.printf("== clean-up\n")
	var left []string
	if l.installStarted {
		if _, err := os.Lstat(l.p.Data); err == nil {
			l.gatherRC(ctx)
			first := false
			if _, err := os.Stat(l.p.Bin); err != nil {
				first = true // install stopped before the copy was placed
			}
			s := step{name: "uninstall (clean-up)", args: []string{"uninstall", "--purge"}, terminal: true, first: first}
			r := l.nestbox(ctx, first, true, false, s.args...)
			l.record(l.commandLine(s), r)
		}
		if _, loaded, err := l.ld.Print(ctx, l.cfg.target(l.p.Label)); err == nil && loaded {
			if err := l.ld.Bootout(ctx, l.cfg.target(l.p.Label)); err != nil {
				l.printf("%s\n", err)
			} else {
				l.printf("launchctl bootout %s: done\n", l.cfg.target(l.p.Label))
				start := l.clk.Now()
				if l.waitLoaded(ctx, false, bootoutWait) {
					l.printf("%s was gone after %s\n", l.p.Label, l.clk.Now().Sub(start).Round(time.Second))
				}
			}
		}
		if ownLabel.MatchString(l.p.Label) {
			if err := os.Remove(l.p.Plist); err == nil {
				l.printf("removed %s\n", l.p.Plist)
			}
		}
	}
	if l.installStarted {
		left = append(left, l.removeRunCopies()...)
	}
	if l.madeRoot {
		// Claude Code's data for the run's folders holds nothing of the
		// owner's: removed by the names the run folder's path gives.
		for _, d := range l.claudeDataDirs() {
			if err := os.RemoveAll(d); err == nil {
				l.printf("removed %s\n", d)
			}
		}
	}
	if l.madeRoot {
		var keys []string
		for _, k := range l.runKeys() {
			if _, had := l.before.Global.Trust[k]; !had {
				keys = append(keys, k)
			}
		}
		removed, err := removeTrustKeys(l.p.ClaudeJSON, keys)
		for _, k := range removed {
			l.printf("removed the key %s under projects in %s\n", k, l.p.ClaudeJSON)
		}
		if err != nil {
			left = append(left, "the run's keys in ~/.claude.json: "+err.Error())
		}
		if safeRoot(l.p.Root) {
			if err := os.RemoveAll(l.p.Root); err != nil {
				left = append(left, "the run folder: "+err.Error())
			} else {
				l.printf("removed %s\n", l.p.Root)
			}
		}
	}
	if l.installStarted {
		left = append(left, l.instanceLeft()...)
	}
	if _, err := os.Lstat(l.p.Root); err == nil && l.madeRoot {
		left = append(left, l.p.Root+" is still there")
	}
	for _, d := range l.claudeDataDirs() {
		left = append(left, "Claude Code's data for the run's folder: "+d)
	}
	after := snapshotOwner(ctx, l.cfg, l.p, l.ld)
	l.printf("\n== the owner's state after\n")
	for _, d := range after.describe() {
		l.printf("%s\n", d)
	}
	diff := compareOwner(l.before, after, l.runKeys(), l.runCopyNames())
	l.printf("%s\n", childLogsNotes(l.before, after, l.runCopyNames()))
	l.printf("\n== left behind\n")
	for _, s := range left {
		l.printf("%s\n", s)
	}
	if l.installStarted {
		l.printf("the Remote Control sessions of the host %s in the Claude app; archive them in the app:\n", l.cfg.HostName)
		for _, ln := range l.rc.lines(l.cfg.HostName) {
			l.printf("  %s\n", ln)
		}
	}
	if len(left) == 0 && !l.installStarted {
		l.printf("nothing\n")
	}
	l.printf("\n")
	l.checked("clean-up", left)
	l.printf("== the owner's state compared\n")
	l.checked("the owner's state", diff)
}

// safeRoot says whether a path is a folder the run may remove whole: a
// folder of its own form directly under /tmp.
func safeRoot(p string) bool {
	return rootForm.MatchString(p)
}

var rootForm = regexp.MustCompile(`^(/private)?/tmp/nblive-[0-9a-z-]+$`)

// claudeDataDirs lists Claude Code's per-folder data for the run's folders
// that is there: Claude Code names it after the path with every character
// but letters and digits written as "-", so the run's folders are those
// named after the run folder's path or a path in it.
func (l *live) claudeDataDirs() []string {
	ents, err := os.ReadDir(l.p.ProjectsDir)
	if err != nil {
		return nil
	}
	var prefixes []string
	for _, k := range spellings(l.p.Root) {
		prefixes = append(prefixes, projectDirName(k))
	}
	var out []string
	for _, e := range ents {
		for _, pre := range prefixes {
			if e.Name() == pre || strings.HasPrefix(e.Name(), pre+"-") {
				out = append(out, filepath.Join(l.p.ProjectsDir, e.Name()))
				break
			}
		}
	}
	return out
}

var notAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

func projectDirName(path string) string { return notAlnum.ReplaceAllString(path, "-") }

// summary ends the capture.
func (l *live) summary() {
	if l.installStarted {
		fmt.Fprintf(l.tell, "Remote Control sessions and environments of the host %s to archive in the Claude app:\n", l.cfg.HostName)
		for _, ln := range l.rc.lines(l.cfg.HostName) {
			fmt.Fprintf(l.tell, "  %s\n", ln)
		}
	}
	l.printf("== result\n")
	if n := len(l.notLooked); n > 0 {
		l.printf("not looked at: %d\n", n)
		fmt.Fprintf(l.tell, "not looked at: %d\n", n)
		for _, s := range l.notLooked {
			l.printf("- %s\n", s)
			fmt.Fprintf(l.tell, "  %s\n", s)
		}
		if len(l.failed) == 0 {
			l.printf("every other check passed\n")
			fmt.Fprintf(l.tell, "every other check passed\n")
			return
		}
	}
	if len(l.failed) == 0 {
		l.printf("every check passed\n")
		fmt.Fprintf(l.tell, "every check passed\n")
		return
	}
	l.printf("checks failed: %d\n", len(l.failed))
	for _, f := range l.failed {
		l.printf("- %s\n", f)
	}
	fmt.Fprintf(l.tell, "checks failed: %d; see the capture\n", len(l.failed))
}
