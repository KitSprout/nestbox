package keeper

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/keeper/versionfile"
	"nestbox/internal/logx"
)

// The warden outside a switch of versions: which executable the keeper starts as
// it, how it is asked to end, and what follows its end. A new version's warden
// is started by the switch that goes to it (switchrolling.go, switchstart.go).

// wardenRun is what the keeper knows of the running warden's end.
type wardenRun struct {
	askedEnd bool        // it said that it is ending by its own request
	grace    clock.Timer // the stop grace, once it was asked to end
}

// errUnproven answers every message but hello from a new version's warden.
var errUnproven = logx.Code(errors.New("refused: this warden is on trial and has not said its hello"), ipc.CodeUnproven)

// ownExe is the keeper's own executable (Config.WardenExe may name the link
// bin/nestbox), resolved once, the first time it is asked (the keeper's start):
// bin/nestbox moving while this keeper runs does not change what it is.
func (k *keeper) ownExe() string {
	if k.own == "" {
		k.own = k.cfg.WardenExe
		if abs, err := filepath.Abs(k.own); err == nil {
			k.own = abs
		}
		if r, err := filepath.EvalSymlinks(k.own); err == nil {
			k.own = r
		}
	}
	return k.own
}

// knownGood is the known-good warden, its executable and version: the version
// that bin/nestbox names. It is the keeper's own where the link names no version
// placed under versions/nestbox, or one that knows neither this keeper's state nor
// its messages, or whose file the last start could not use, and in the keeper of a
// switch's new version, which is there to stay whether or not the link could be moved yet.
func (k *keeper) knownGood() (exe, version string) {
	own := k.ownExe()
	exe, version = k.linked()
	if exe == "" || exe == own || exe == k.unusable || k.ownOnly || statefile.WroteOlder(version) {
		return own, k.cfg.Version
	}
	return exe, version
}

// linked is the version placed under versions/nestbox that bin/nestbox names, "" for
// none. Its file may be gone.
func (k *keeper) linked() (exe, version string) {
	target, err := os.Readlink(k.cfg.Layout.Bin())
	if err != nil {
		return "", ""
	}
	version = filepath.Base(filepath.Dir(target))
	placed := k.cfg.Layout.NestboxExe(version)
	exe, err = filepath.EvalSymlinks(placed)
	if err != nil && target == placed {
		return placed, version // named as an update writes it
	}
	if named, nerr := k.binTarget(); err != nil || nerr != nil || named != exe {
		return "", ""
	}
	return exe, version
}

// refuseWardenFile logs a warden file that failed its file check and keeps a
// warden_file_refused record naming the check, for the warden's next hello.
func (k *keeper) refuseWardenFile(version string, err error, msg string) {
	k.log.WarnErr("warden.file_refused", err, msg, "version", version, "check", logx.CodeOf(err))
	k.st.PendingRecords = append(k.st.PendingRecords, ipc.Record{At: k.clk.Now(), Kind: ipc.RecordWardenFileRefused,
		Version: version, Detail: logx.CodeOf(err) + ": " + err.Error()})
	k.save()
}

// startWarden starts the warden: the new version's in the stage `services` of a
// switch, otherwise the known-good one. Where the file of that cannot be used, the
// keeper's own executable starts, which is never refused: there is nothing else to
// go back to. A start that fails is made again after the restart delays.
func (k *keeper) startWarden() {
	if k.inServices() {
		k.startServicesWarden()
		return
	}
	own, before := k.ownExe(), k.unusable
	k.unusable = "" // it may have been put right
	exe, version := k.knownGood()
	if exe != own {
		if err := versionfile.CheckFile(exe, os.Getuid()); err != nil {
			if before != exe { // told once, however often a warden starts
				k.refuseWardenFile(version, err, "The known-good warden fails its file check; starting this keeper's own executable.")
			}
			k.unusable, exe = exe, own
		}
	}
	_, err := k.launchWarden(exe)
	if err != nil && exe != own && fileError(err) {
		k.log.WarnErr("warden.start", logx.Code(err, "known_good_unusable"), "The known-good warden cannot be started; starting this keeper's own executable.",
			"known_good", exe, "known_good_version", version, "exe", own)
		k.unusable = exe // before the hello, which names the version that starts
		_, err = k.launchWarden(own)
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

// wardenListens says whether service states go to the warden: not while the
// old warden ends for a switch or the new one is unproven, when the keeper notes a
// service's end for whichever warden says hello next.
func (k *keeper) wardenListens() bool {
	ending := k.sw.now != nil && k.sw.now.next != nil
	return k.conn != nil && !ending && !k.switchUnproven()
}

// onWardenExited is the loop's turn after a warden has ended that no switch waits
// for: one that ended by its own request (a restart of everything) starts again at
// once and that counts toward no delay; any other after the restart delays.
func (k *keeper) onWardenExited() {
	k.stopGrace()
	if k.warden.askedEnd && !k.shuttingDown {
		k.log.Info("warden.asked_end", "The warden ended by its own request; it starts again at once.")
		k.startWarden()
		return
	}
	k.scheduleWarden()
}

func exitErrText(err error) string {
	if err == nil {
		return "exit status 0"
	}
	return err.Error()
}

// endWarden asks the running warden to end: SIGTERM to its pid only, since it
// runs in the keeper's process group, and SIGKILL after the stop grace
// (onWardenGrace).
func (k *keeper) endWarden() {
	if k.wardenExit == nil || k.wcmd == nil || k.wcmd.Process == nil {
		return
	}
	if k.conn != nil {
		k.lines.LastWords(k.conn, false)
	}
	_ = k.wcmd.Process.Signal(syscall.SIGTERM)
	k.warden.grace = k.clk.NewTimer(scaled(ipc.StopGrace, k.cfg.TimerScale))
}

// onWardenGrace kills a warden that did not end within the stop grace.
func (k *keeper) onWardenGrace() {
	k.warden.grace = nil
	if k.wardenExit == nil || k.wcmd == nil || k.wcmd.Process == nil {
		return
	}
	k.log.Warn("warden.stop", "stop_grace_passed", "The warden did not end within the stop grace; killing it.", "pid", k.wcmd.Process.Pid)
	_ = k.wcmd.Process.Kill()
}

// wardenGrace is that wait for the loop's select, nil when there is none.
func (k *keeper) wardenGrace() <-chan time.Time {
	if k.warden.grace == nil {
		return nil
	}
	return k.warden.grace.C()
}

func (k *keeper) stopGrace() {
	if k.warden.grace != nil {
		k.warden.grace.Stop()
		k.warden.grace = nil
	}
}
