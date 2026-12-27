package keeper

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

// The warden upgrade with health-based rollback. The warden asks for a new
// warden executable with upgrade_warden; the keeper checks the file, ends the
// old warden (the services are not touched) and starts the new one up to
// trialFailLimit times. Each start has wardenHelloTimeout for a hello: until
// then the new warden is refused everything; after it, it is trusted. It
// becomes the known-good warden once a start has run knownGoodAfter; a start
// that ends sooner, with or without a hello, has failed. After the last failed
// start the known-good warden starts again, the version goes on the keeper's
// bad list, and a pending record tells the warden at its next hello.
//
// The loop's interface: startFirstWarden at the keeper's start, startWarden
// for every later start, onWardenExited when the warden process has exited,
// trialUnproven and trialHello for the warden's messages, onUpgradeWarden for
// the request, wardenListens for service states, and upgradeTimers with
// onTrialWait and onWardenGrace for the trial's waits.

// The fixed values of the trials.
const (
	// trialFailLimit is how many failed trials of a new warden or keeper
	// version list it bad, and how many attempts the switch of an install,
	// or of an automatic update that converts nothing, has when it is cut off.
	//
	//nestbox:fixed trial_fail_limit
	trialFailLimit = 3
	// wardenHelloTimeout is how long a warden on trial has for its hello.
	//
	//nestbox:fixed warden_hello_timeout
	wardenHelloTimeout = 60 * time.Second
	// knownGoodAfter is the running time that makes a new warden known-good,
	// and the answering time that makes a new keeper healthy, when the warden
	// that asked for the trial gave none (trialTime).
	knownGoodAfter = 10 * time.Minute
)

// Why a start of the trial failed, as the rollback's record names it (the
// nominal durations, whatever TimerScale is).
var (
	failNoHello = fmt.Sprintf("no hello within %ds", int(wardenHelloTimeout/time.Second))
	failRestart = "ended by a keeper restart"
)

// failEnded is why a start that ended inside its trial time failed.
func failEnded(trial time.Duration) string {
	if trial%time.Minute == 0 {
		return fmt.Sprintf("ended within %dm of its start", int(trial/time.Minute))
	}
	return fmt.Sprintf("ended within %s of its start", trial)
}

// trialTime is how long a new version must run well: the time recorded with
// its trial, knownGoodAfter when none is. Zero is no such wait; the start
// check (a hello, an answered health) stays.
func trialTime(recorded *ipc.Duration) time.Duration {
	if recorded == nil {
		return knownGoodAfter
	}
	return max(time.Duration(*recorded), 0)
}

// wardenTrialEnds is when the warden on trial becomes known-good if its
// start runs on; zero with no trial running.
func (k *keeper) wardenTrialEnds() time.Time {
	t := k.trial()
	if t == nil || k.up.stoppingOld || k.wardenExit == nil {
		return time.Time{}
	}
	return k.wardenStart.Add(scaled(trialTime(t.TrialTime), k.cfg.TimerScale))
}

// upgrade is the part of a warden upgrade in progress kept only in memory; the
// trial itself (executable, version, starts, failures) is in the state file.
type upgrade struct {
	stoppingOld bool        // the old warden was sent SIGTERM; its exit starts the trial
	proven      bool        // the running start said its qualifying hello
	ending      bool        // the running start's hello wait passed; it was sent SIGTERM
	askedEnd    bool        // the running warden said it is ending by its own request
	wait        clock.Timer // the running start's hello wait, then (proven) the rest of its knownGoodAfter
	grace       clock.Timer // the stop grace of the warden being ended
}

// errUnproven answers every message but hello from a warden on trial.
var errUnproven = errors.New("refused: this warden is on trial and has not said its hello")

// versions is the state's warden record, created when missing.
func (k *keeper) versions() *WardenVersions {
	if k.st.WardenVersions == nil {
		k.st.WardenVersions = &WardenVersions{}
	}
	return k.st.WardenVersions
}

func (k *keeper) trial() *WardenTrial {
	if k.st.WardenVersions == nil {
		return nil
	}
	return k.st.WardenVersions.Trial
}

// forgetBad takes a version off the bad list: the user asked for it once
// more. It goes back on after a failed trial as before.
func (k *keeper) forgetBad(version string) {
	if k.st.WardenVersions == nil || !slices.Contains(k.st.WardenVersions.Bad, version) {
		return
	}
	k.st.WardenVersions.Bad = slices.DeleteFunc(k.st.WardenVersions.Bad, func(v string) bool { return v == version })
	k.save()
}

func (k *keeper) bad() []string {
	if k.st.WardenVersions == nil {
		return nil
	}
	return k.st.WardenVersions.Bad
}

// knownGood is the known-good warden: the record, or the keeper's own
// executable while there is none (chooseWarden records one at start).
func (k *keeper) knownGood() KnownGoodWarden {
	if v := k.st.WardenVersions; v != nil && v.KnownGood != nil {
		return *v.KnownGood
	}
	return k.ownWarden()
}

// ownWarden is the keeper's own executable as a warden (Config.WardenExe may
// name the bin/nestbox link), resolved, so the record does not move when the
// link does. It is resolved once, the first time it is asked (the keeper's
// start): bin/nestbox moving while this keeper runs does not change what its
// own executable is.
func (k *keeper) ownWarden() KnownGoodWarden {
	if k.own == nil {
		exe := k.cfg.WardenExe
		if abs, err := filepath.Abs(exe); err == nil {
			exe = abs
		}
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		k.own = &KnownGoodWarden{Exe: exe, Version: k.cfg.Version, Keeper: k.cfg.Version}
	}
	return *k.own
}

// ofLineage says whether this keeper may start the recorded known-good warden
// kg: it is of the version that recorded it or of that warden's version, or
// it is the new keeper on trial (keepertrial.go) and the keeper it came from
// was of that lineage; so a new keeper does not start its own executable as
// the warden, which would upgrade the warden without a warden trial.
func (k *keeper) ofLineage(kg KnownGoodWarden) bool {
	v := k.cfg.Version
	if kg.Keeper == v || kg.Version == v {
		return true
	}
	t := k.st.KeeperTrial
	return t != nil && t.Version == v && (kg.Keeper == t.From || kg.Version == t.From)
}

// chooseWarden settles which warden executable the keeper starts, at its start
// and before every start that is not a trial start (startWarden; a rollback's
// included): the recorded known-good one when this keeper is of its lineage
// (ofLineage) and the file still passes the checks; otherwise its own
// executable, recorded as known-good by its own version (never refused, for the
// bad list or the checks: there is nothing to fall back to). A known-good file
// that fails the checks is refused and reported (warden_file_refused). A trial
// is kept while this lineage holds, whichever keeper of it began the trial, and
// dropped otherwise. The record is kept under this keeper's version
// (claimKnownGood). It says whether the record changed.
func (k *keeper) chooseWarden() bool {
	v := k.versions()
	own := k.ownWarden()
	kg := v.KnownGood
	switch {
	case kg == nil:
		k.log.Info("warden.choose", "No known-good warden is recorded; starting this keeper's own executable.",
			"exe", own.Exe, "version", own.Version)
	case !k.ofLineage(*kg):
		k.log.Info("warden.choose", "The known-good warden was recorded by a keeper of another version; starting this keeper's own executable.",
			"known_good", kg.Exe, "known_good_version", kg.Version, "recorded_by", kg.Keeper, "exe", own.Exe)
	case kg.Exe == own.Exe:
		return k.claimKnownGood() // the keeper's own executable: started as it is
	default:
		err := checkWardenFile(kg.Exe, os.Getuid())
		if err == nil {
			return k.claimKnownGood()
		}
		k.refuseWardenFile(kg.Version, err, "The known-good warden fails its file check; starting this keeper's own executable.")
		v.KnownGood = &own
		return true // the same keeper version: a trial continues, with this executable to go back to
	}
	if t := v.Trial; t != nil {
		k.log.Info("warden.trial", "The warden trial was begun under a keeper of another lineage; it is dropped.",
			"version", t.Version, "starts", t.Attempts, "of", trialFailLimit)
		v.Trial = nil
	}
	v.KnownGood = &own
	return true
}

// claimKnownGood records the known-good warden, which this keeper may start,
// under this keeper's version, and says whether that changed the record. A
// keeper of the version before that starts later then takes it for no warden
// of its own and starts its own executable, instead of the newer warden, which
// would bring the newer keeper back. A keeper on trial leaves the record as it
// is: the version before runs again if the trial fails, with that warden.
func (k *keeper) claimKnownGood() bool {
	kg := k.versions().KnownGood
	if kg == nil || kg.Keeper == k.cfg.Version || k.onKeeperTrial() || !k.ofLineage(*kg) {
		return false
	}
	kg.Keeper = k.cfg.Version
	return true
}

// refuseWardenFile logs a warden file that failed its file check and keeps a
// warden_file_refused record naming the check, for the warden's next hello.
func (k *keeper) refuseWardenFile(version string, err error, msg string) {
	k.log.WarnErr("warden.file_refused", err, msg, "version", version, "check", logx.CodeOf(err))
	k.st.PendingRecords = append(k.st.PendingRecords, ipc.Record{At: k.clk.Now(), Kind: ipc.RecordWardenFileRefused,
		Version: version, Detail: logx.CodeOf(err) + ": " + err.Error()})
}

// startFirstWarden starts the warden at the keeper's start (after the
// leftovers are ended): a trial the previous run left continues with its next
// start, or rolls back at once when its starts are used.
func (k *keeper) startFirstWarden() {
	k.chooseWarden()
	k.save()
	if t := k.trial(); t != nil {
		for len(t.Failures) < t.Attempts { // the start that ran when the last keeper ended
			t.Failures = append(t.Failures, failRestart)
		}
		if t.Attempts >= trialFailLimit {
			k.log.Info("warden.trial", "The warden trial used its starts before this keeper started.", "version", t.Version, "starts", t.Attempts)
			k.rollBack()
			return
		}
		k.log.Info("warden.trial", "The warden trial continues with its next start.", "version", t.Version, "start", t.Attempts+1, "of", trialFailLimit)
	}
	k.startWarden()
}

// startWarden starts the current warden executable: the trial's during a
// trial, otherwise the known-good one as chooseWarden settles it then (every
// such start, not only the keeper's first). A known-good warden whose start
// fails because of its file (gone, not a program, not permitted) is replaced
// by the keeper's own executable, recorded and logged; any other failed start
// is retried with the restart delays.
func (k *keeper) startWarden() {
	if k.trial() != nil {
		k.startTrialWarden()
		return
	}
	if k.chooseWarden() {
		k.save()
	}
	kg := k.knownGood()
	_, err := k.launchWarden(kg.Exe)
	if own := k.ownWarden(); err != nil && kg.Exe != own.Exe && fileError(err) {
		k.log.WarnErr("warden.start", logx.Code(err, "known_good_unusable"), "The known-good warden cannot be started; starting this keeper's own executable.",
			"known_good", kg.Exe, "known_good_version", kg.Version, "exe", own.Exe)
		k.versions().KnownGood = &own
		k.save()
		_, err = k.launchWarden(own.Exe)
	}
	if err != nil {
		k.log.WarnErr("warden.start", logx.Code(err, "warden_start_failed"), "Starting the warden failed.")
		k.scheduleWarden()
	}
}

// fileError says whether a start failed because of the executable itself, not
// a passing condition such as EAGAIN.
func fileError(err error) bool {
	for _, e := range []syscall.Errno{syscall.ENOENT, syscall.ENOEXEC, syscall.EACCES, syscall.EPERM} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// startTrialWarden makes the trial's next start: the count is saved first,
// the file checked again, then the warden started with wardenHelloTimeout for
// its hello. A start that cannot be made has used its turn, and the record
// names why; a file that fails its check is also reported.
func (k *keeper) startTrialWarden() {
	t := k.trial()
	if t == nil {
		return
	}
	t.Attempts++
	k.save()
	err := checkWardenFile(t.Exe, os.Getuid())
	pid := 0
	if err != nil {
		k.refuseWardenFile(t.Version, err, "The warden on trial fails its file check; it is not started.")
	} else {
		pid, err = k.launchWarden(t.Exe)
	}
	if err != nil {
		// Its own reason, for the record, not a missing hello.
		k.trialStartFailed(fmt.Sprintf("could not be started (%v)", err), "not_started", err)
		return
	}
	wait := scaled(wardenHelloTimeout, k.cfg.TimerScale)
	k.up.wait = k.clk.NewTimer(wait)
	k.log.Info("warden.trial.start", "A start of the warden on trial; waiting for its hello.",
		"version", t.Version, "start", t.Attempts, "of", trialFailLimit, "pid", pid, "wait", wait)
}

// trialStartFailed ends one start of the trial, noting why (kind, for the
// record; code and cause, for the log): the next start follows after the
// warden restart delay, the rollback after the last.
func (k *keeper) trialStartFailed(kind, code string, cause error) {
	t := k.trial()
	if t == nil {
		return
	}
	k.stopUpgradeTimers()
	k.up.ending, k.up.proven = false, false
	t.Failures = append(t.Failures, kind)
	log := k.log.With("version", t.Version, "start", t.Attempts, "of", trialFailLimit, "why", kind)
	if t.Attempts >= trialFailLimit {
		log.WarnErr("warden.trial.fail", logx.Code(cause, code), "A start of the warden on trial failed; rolling back.")
		k.rollBack()
		return
	}
	k.save()
	d := scaled(ipc.DefaultRestart().DelayFor(t.Attempts), k.cfg.TimerScale)
	k.wardenTimer = k.clk.NewTimer(d)
	log.WarnErr("warden.trial.fail", logx.Code(cause, code), "A start of the warden on trial failed; the next start follows after a delay.", "delay", d)
}

// rollBack ends a failed trial: the trial's version goes on the keeper's
// bad list, one pending record is added (delivered at the next hello, then
// cleared: once), and the known-good warden starts again, as chooseWarden
// and startWarden settle it; the record and the log name the version
// actually started.
func (k *keeper) rollBack() {
	v := k.versions()
	t := v.Trial
	if t == nil {
		return
	}
	if !slices.Contains(v.Bad, t.Version) {
		v.Bad = append(v.Bad, t.Version)
	}
	v.Trial = nil
	k.chooseWarden()
	to := k.knownGood().Version
	k.st.PendingRecords = append(k.st.PendingRecords, ipc.Record{At: k.clk.Now(), Kind: ipc.RecordRolledBack, Version: t.Version, Detail: wardenDetail(t, to)})
	i := len(k.st.PendingRecords) - 1
	k.endTrial(false)
	k.startWarden()
	if now := k.knownGood().Version; now != to {
		// The start fell back to the keeper's own executable (startWarden).
		to = now
		k.st.PendingRecords[i].Detail = wardenDetail(t, to)
		k.save()
	}
	k.log.Info("warden.rollback", "Rolled back to the known-good warden.", "from", t.Version, "to", to, "detail", wardenDetail(t, to))
}

func wardenDetail(t *WardenTrial, to string) string {
	return rollbackDetail("warden", t.Version, to, t.Failures, "starts")
}

// rollbackDetail is a rollback record's detail (nestbox_rolled_back): the
// role, the versions, and why each start or attempt failed.
func rollbackDetail(role, from, to string, failures []string, unit string) string {
	f := failures
	same := len(f) > 0
	for _, x := range f {
		same = same && x == f[0]
	}
	if same {
		return fmt.Sprintf("%s %s -> %s: %s in %d %s", role, from, to, f[0], len(f), unit)
	}
	return fmt.Sprintf("%s %s -> %s: %d %s failed: %s", role, from, to, len(f), unit, strings.Join(f, "; "))
}

// endTrial ends the trial, kept (its executable becomes the known-good
// warden, recorded by this keeper's version) or not (rollBack), with its
// flags, timers and the warden's restart count, and saves.
func (k *keeper) endTrial(kept bool) {
	v := k.versions()
	if t := v.Trial; t != nil && kept {
		v.KnownGood = &KnownGoodWarden{Exe: t.Exe, Version: t.Version, Keeper: k.cfg.Version}
	}
	v.Trial = nil
	k.stopUpgradeTimers()
	k.up = upgrade{}
	k.wardenTries = 0
	k.save()
}

// onUpgradeWarden handles upgrade_warden: after the checks the ack goes
// first, then the trial is saved and the old warden ended (SIGTERM to its pid
// only: it runs in the keeper's process group); its exit starts the trial's
// first start. No supervisor is told anything.
func (k *keeper) onUpgradeWarden(m ipc.Message, ack func(error)) {
	log := k.log.WithCID(m.CID).With("version", m.Version, "exe", m.Exe)
	if m.Retry {
		k.forgetBad(m.Version)
	}
	exe, err := k.checkUpgrade(m.Exe, m.Version)
	if err != nil {
		log.WarnErr("warden.upgrade", err, "The warden upgrade is refused.")
		ack(err)
		return
	}
	ack(nil)
	k.versions().Trial = &WardenTrial{Exe: exe, Version: m.Version, TrialTime: m.TrialTime}
	k.save()
	if k.wardenExit == nil { // no warden process: cannot happen, the request came from one
		log.Info("warden.upgrade", "Upgrading the warden; no warden runs.", "from", k.knownGood().Version)
		k.startWarden()
		return
	}
	k.up.stoppingOld = true
	k.endWarden()
	log.Info("warden.upgrade", "Upgrading the warden: ending the old warden; the services keep running.", "from", k.knownGood().Version)
}

// checkUpgrade checks an upgrade_warden request before anything stops and
// returns the executable resolved, as the trial records it. It is also
// refused while this keeper is itself a new keeper on trial, unfinished or
// stable, so the two trials never mix (keepertrial.go).
func (k *keeper) checkUpgrade(exe, version string) (string, error) {
	if k.shuttingDown {
		return "", logx.Code(errors.New("the keeper is shutting down"), "shutting_down")
	}
	if t := k.trial(); t != nil {
		return "", logx.Code(fmt.Errorf("a warden trial is already running (%s, start %d of %d)", t.Version, t.Attempts, trialFailLimit), "trial_running")
	}
	if k.onKeeperTrial() {
		return "", errOnTrial(k.st.KeeperTrial)
	}
	if err := k.checkVersionPath(exe, version); err != nil {
		return "", err
	}
	if version == k.knownGood().Version {
		return "", logx.Code(fmt.Errorf("version %s is the known-good warden's", version), "same_version")
	}
	if slices.Contains(k.bad(), version) {
		return "", logx.Code(fmt.Errorf("version %s is on the keeper's bad list", version), "bad_version")
	}
	return k.checkVersionFile(exe, version)
}

// The checks a new version's file must pass, as warden_file_refused names
// them.
const (
	checkVersionPathCode = "not_version_path"
	checkOutsideCode     = "outside_version"
	checkMissingCode     = "missing"
	checkRegularCode     = "not_regular"
	checkExecutableCode  = "not_executable"
	checkWritableCode    = "writable"
	checkOwnerCode       = "not_owner"
)

// checkVersionPath is the first half of the upgrade checks of a new version's
// executable, for upgrade_warden and upgrade_keeper: the version is one path
// element and exe is exactly <data>/versions/nestbox/<version>/nestbox.
func (k *keeper) checkVersionPath(exe, version string) error {
	if version == "" || version == "." || version == ".." || strings.ContainsAny(version, "/\x00") {
		return logx.Code(fmt.Errorf("version %q is not one path element", version), checkVersionPathCode)
	}
	want := k.cfg.Layout.NestboxExe(version)
	if !filepath.IsAbs(exe) || exe != want {
		return logx.Code(fmt.Errorf("exe %q is not %s", exe, want), checkVersionPathCode)
	}
	return nil
}

// checkVersionFile is the second half: exe, resolved, stays inside its
// version's folder and passes checkWardenFile. It returns exe resolved.
func (k *keeper) checkVersionFile(exe, version string) (string, error) {
	res, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", logx.Code(err, checkMissingCode)
	}
	// The version folder is taken under versions/nestbox resolved, not
	// resolved itself: a version folder that is a link elsewhere does not
	// count (the data location itself may be under one: /tmp on macOS).
	dir := k.cfg.Layout.NestboxDir(version)
	root, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil {
		return "", logx.Code(err, checkMissingCode)
	}
	if !strings.HasPrefix(res, filepath.Join(root, version)+string(filepath.Separator)) {
		return "", logx.Code(fmt.Errorf("%s resolves to %s, outside %s", exe, res, dir), checkOutsideCode)
	}
	if err := checkWardenFile(res, os.Getuid()); err != nil {
		return "", err
	}
	return res, nil
}

// checkWardenFile says whether path may be started as a warden or a keeper
// (the upgrade's file checks): after resolving links a regular file,
// executable by its owner, owned by uid (the keeper's) and writable by no one
// else. The error carries the failed check as its reason code.
func checkWardenFile(path string, uid int) error {
	fi, err := os.Stat(path)
	if err != nil {
		return logx.Code(err, checkMissingCode)
	}
	if !fi.Mode().IsRegular() {
		return logx.Code(fmt.Errorf("%s is not a regular file", path), checkRegularCode)
	}
	perm := fi.Mode().Perm()
	if perm&0o100 == 0 {
		return logx.Code(fmt.Errorf("%s is not executable (%v)", path, perm), checkExecutableCode)
	}
	if perm&0o022 != 0 {
		return logx.Code(fmt.Errorf("%s is writable by group or others (%v)", path, perm), checkWritableCode)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != uid {
		return logx.Code(fmt.Errorf("%s is not owned by uid %d", path, uid), checkOwnerCode)
	}
	return nil
}

// trialUnproven says whether the connected warden is on trial and has not said
// its qualifying hello: every message of it but hello is refused.
func (k *keeper) trialUnproven() bool {
	return k.trial() != nil && !k.up.stoppingOld && !k.up.proven
}

// wardenListens says whether service states go to the warden: not while the
// old warden ends for an upgrade or a switch or the new one is unproven, when
// the keeper notes a service's end for whichever warden says hello next.
func (k *keeper) wardenListens() bool {
	ending := k.sw.now != nil && k.sw.now.next != nil
	return k.conn != nil && !ending && !k.switchUnproven() && (k.trial() == nil || k.up.proven)
}

// trialHello decides what a hello means during a trial: a hello of the trial's
// version from a warden within its hello timeout ends its unproven state (the
// hello is then handled as usual, and its messages acted on), and the rest of
// the start's knownGoodAfter begins; any other is logged and not counted. It
// says whether the hello is handled as usual.
func (k *keeper) trialHello(m ipc.Message) bool {
	t := k.trial()
	if t == nil || k.up.stoppingOld || k.up.proven {
		return true
	}
	if m.Program != "warden" || m.Version != t.Version || k.up.ending {
		k.log.Warn("warden.trial.hello", "hello_not_counted", "A hello during the warden trial is not counted.",
			"program", m.Program, "hello_version", m.Version, "version", t.Version, "start", t.Attempts, "of", trialFailLimit, "wait_over", k.up.ending)
		return false
	}
	k.up.proven = true
	if k.up.wait != nil {
		k.up.wait.Stop()
	}
	stable := scaled(trialTime(t.TrialTime), k.cfg.TimerScale)
	left := max(stable-k.clk.Now().Sub(k.wardenStart), 0)
	k.up.wait = k.clk.NewTimer(left)
	k.log.Info("warden.trial.hello", "The warden on trial said hello; it becomes known-good once this start has run long enough.",
		"version", t.Version, "start", t.Attempts, "of", trialFailLimit, "stable_after", stable, "left", left)
	if left == 0 {
		k.up.wait.Stop()
		k.onTrialWait()
	}
	return true
}

// onWardenExited is the loop's turn after the warden process has exited: the
// old warden ended for an upgrade starts the trial at once; a trial warden's
// exit ends its start; any other is restarted by the restart rule.
func (k *keeper) onWardenExited(err error) {
	k.stopGrace()
	switch {
	case k.up.stoppingOld:
		k.up.stoppingOld = false
		k.startWarden()
	case k.trial() != nil && k.up.proven && k.up.askedEnd:
		// The warden asked to end (a restart of everything): not a failed
		// start. The start's count is given back, and the same version starts
		// again.
		t := k.trial()
		k.stopUpgradeTimers()
		k.up.ending, k.up.proven = false, false
		t.Attempts--
		k.save()
		k.log.Info("warden.trial.asked_end", "The warden on trial ended by its own request; the start is not counted.",
			"version", t.Version, "start", t.Attempts, "of", trialFailLimit)
		k.startWarden()
	case k.trial() != nil:
		trial := trialTime(k.trial().TrialTime)
		switch {
		case k.up.proven:
			k.trialStartFailed(failEnded(trial), "ended_early", fmt.Errorf("ended %s after its start, inside the %s it must run: %s",
				k.clk.Now().Sub(k.wardenStart), scaled(trial, k.cfg.TimerScale), exitErrText(err)))
		case k.up.ending:
			k.trialStartFailed(failNoHello, "no_hello", fmt.Errorf("no hello within %s", scaled(wardenHelloTimeout, k.cfg.TimerScale)))
		default:
			k.trialStartFailed(failNoHello, "exited_before_hello", fmt.Errorf("exited before its hello: %s", exitErrText(err)))
		}
	case k.up.askedEnd && !k.shuttingDown:
		// The warden asked to end (a restart of everything): it is started
		// again at once, with no back-off wait, and the end does not count
		// toward the back-off. It is no failure.
		k.log.Info("warden.asked_end", "The warden ended by its own request; it starts again at once.")
		k.startWarden()
	default:
		k.scheduleWarden()
	}
}

func exitErrText(err error) string {
	if err == nil {
		return "exit status 0"
	}
	return err.Error()
}

// endWarden asks the running warden to end: SIGTERM to its pid, SIGKILL after
// the stop grace (onWardenGrace).
func (k *keeper) endWarden() {
	if k.wardenExit == nil || k.wcmd == nil || k.wcmd.Process == nil {
		return
	}
	_ = k.wcmd.Process.Signal(syscall.SIGTERM)
	k.up.grace = k.clk.NewTimer(scaled(ipc.StopGrace, k.cfg.TimerScale))
}

// onWardenGrace kills a warden that did not end within the stop grace.
func (k *keeper) onWardenGrace() {
	k.up.grace = nil
	if k.wardenExit == nil || k.wcmd == nil || k.wcmd.Process == nil {
		return
	}
	k.log.Warn("warden.stop", "stop_grace_passed", "The warden did not end within the stop grace; killing it.", "pid", k.wcmd.Process.Pid)
	_ = k.wcmd.Process.Kill()
}

// onTrialWait is the end of the running start's wait: for a proven start the
// end of its knownGoodAfter, when its executable becomes the known-good
// warden; otherwise the end of its hello timeout, when it is ended (its exit
// then ends the start, onWardenExited).
func (k *keeper) onTrialWait() {
	k.up.wait = nil
	t := k.trial()
	if t == nil || k.wardenExit == nil {
		return
	}
	if k.up.proven {
		k.endTrial(true)
		k.log.Info("warden.known_good", "The warden on trial has run long enough; it is the known-good warden now.",
			"version", t.Version, "start", t.Attempts, "of", trialFailLimit)
		return
	}
	k.up.ending = true
	k.endWarden()
	k.log.Warn("warden.trial.no_hello", "no_hello", "The warden on trial said no hello in time; ending it.",
		"version", t.Version, "start", t.Attempts, "of", trialFailLimit, "wait", scaled(wardenHelloTimeout, k.cfg.TimerScale))
}

// upgradeTimers are the trial's waits for the loop's select (nil when not
// waiting).
func (k *keeper) upgradeTimers() (wait, grace <-chan time.Time) {
	if k.up.wait != nil {
		wait = k.up.wait.C()
	}
	if k.up.grace != nil {
		grace = k.up.grace.C()
	}
	return wait, grace
}

func (k *keeper) stopUpgradeTimers() {
	if k.up.wait != nil {
		k.up.wait.Stop()
		k.up.wait = nil
	}
	k.stopGrace()
}

func (k *keeper) stopGrace() {
	if k.up.grace != nil {
		k.up.grace.Stop()
		k.up.grace = nil
	}
}
