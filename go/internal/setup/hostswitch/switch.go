package hostswitch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/program"
	"nestbox/internal/setup/reach"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/switchlog/stages"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

// Where a host already has a version, placing another one is a switch of
// versions, written into the journal before anything stops. Install checks the
// host, places the program and hands the switch to the keeper, which drives
// it; install then only reads the journal. Where the warden does not answer, or
// the request is not known to it, install drives the switch itself up to the
// links that name the version, and the keeper that starts goes on from the
// journal.

const (
	// OpSwitchBegin is the warden's operation that hands a prepared switch to
	// the keeper.
	OpSwitchBegin = "switch_begin"
	// journalSince is the first version whose keeper reads the journal when it
	// starts.
	journalSince = "0.4.1"
	// followPoll is the time between two looks at the journal.
	followPoll = 500 * time.Millisecond
	// takenWait is how long a keeper has to take a switch that the warden was
	// asked to hand to it.
	takenWait = 5 * time.Second
	// startLimit is how long the journal may not be read while the program
	// changes.
	startLimit = 5 * time.Minute
)

// Codes of a refused check, beside those of the journal.
const (
	CodeDataTooNew = "data_too_new"
	CodeDataTooOld = "data_too_old"
)

// switchArgs are the arguments of OpSwitchBegin.
type switchArgs struct {
	Journal string `json:"journal"`
}

// standing is which program bin/nestbox names: the link, the version it is of,
// "" for another file, and whether that is this program.
type standing struct {
	link, Version string
	same          bool
}

func (st *Change) Standing() standing {
	link, err := os.Readlink(st.Cfg.Layout.Bin())
	if err != nil {
		return standing{}
	}
	s := standing{link: link, Version: st.versionOf(link)}
	if s.Version == st.Cfg.Version {
		s.same, _ = program.SameContent(st.Cfg.Self, link)
	}
	return s
}

// ChangeVersion brings the host to this version (toThisVersion). An install that
// was killed had stopped the system service: where this one does not get to
// starting it, the version in place is started again.
func (st *Change) ChangeVersion(ctx context.Context) (ended bool, err error) {
	for range movedTries {
		st.over, st.ByItself = nil, false
		st.goingOn.Store(false)
		ended, err = st.toThisVersion(ctx)
		if errors.Is(err, errAimed) {
			if err := st.Aim(ctx); err != nil {
				return st.startedAgain(ctx, false, err)
			}
			continue
		}
		if !errors.Is(err, errMoved) {
			break
		}
		if st.HandOver.Pressed() {
			err = st.cancelled(switchlog.StageCheck)
			break
		}
		st.HandOver.End()
	}
	if errors.Is(err, errMoved) || errors.Is(err, errAimed) {
		err = st.refusal(switchlog.StageCheck, switchlog.CodeRunning, err)
	}
	return st.startedAgain(ctx, ended, err)
}

// startedAgain is the end of ChangeVersion: where err leaves nestbox stopped that an
// install before this one had stopped, the version in place is started again.
func (st *Change) startedAgain(ctx context.Context, ended bool, err error) (bool, error) {
	if err == nil || !st.leftDown || !st.Registered() || st.Runs() {
		return ended, err
	}
	var e *outcome.SwitchError
	is := errors.As(err, &e)
	if is && (e.InPlace || e.Half || e.Onwards || e.Runs) || !is && ctx.Err() == nil {
		return ended, err
	}
	j, jerr := switchlog.Read(st.Cfg.Layout.SwitchJournal())
	if (jerr != nil || j.UnderWay()) && !readsJournal(st.Standing().Version) {
		return ended, err // the stored data may be converted in part
	}
	serr := st.startUp(ctx)
	if is && serr == nil {
		e.Runs = true
	} else if is {
		e.Reason = joinReason(e.Reason, fmt.Errorf("the system service could not be started again: %w", serr))
	}
	return ended, err
}

// readsJournal says whether the keeper of version goes by the journal when it
// starts.
func readsJournal(version string) bool {
	return releases.ValidVersion(version) && releases.Compare(version, journalSince) >= 0
}

// toThisVersion settles a switch that was cut off and then, where the host has
// or runs another version than this program or holds data of an earlier form,
// switches to this one. ended says that install ends here, the switch being
// handed on or gone on with.
func (st *Change) toThisVersion(ctx context.Context) (ended bool, err error) {
	defer func() { st.Hand().Settle(ctx, st.Standing().Version, st.tookOut) }()
	defer st.FreeClaude()
	before := st.Standing()
	cutOff, err := st.Settle(ctx, before.same)
	if err != nil {
		return false, err
	}
	at := before
	if cutOff == nil {
		st.settlePrograms()
		at = st.Standing() // what was settled can have moved the link
		st.Hand().Settle(ctx, at.Version, false)
	}
	loaded, err := st.Up(ctx)
	if err != nil {
		return false, err
	}
	st.WasUp = loaded || st.leftDown && st.Registered()
	if err := st.aimed(); err != nil && cutOff == nil {
		return false, err
	}
	if cutOff != nil {
		return true, st.goOn(ctx, cutOff, loaded)
	}
	if before.same && at.link != before.link {
		// This program was in place, and the switch from it had succeeded.
		j, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
		if err != nil {
			return false, err
		}
		st.Report.From, st.Report.Version = j.From, j.To
		return true, st.finish(ctx, j, loaded)
	}
	older := (at.same || at.link == "") && st.dataOlder(ctx)
	if at.link == "" && !older {
		return false, nil // no version yet: the first step places this one
	}
	from := at.Version
	var v reach.View
	answers := false
	if loaded && st.Cfg.Warden != nil {
		v, err = reach.Status(ctx, st.Cfg.Warden)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		answers = err == nil
	}
	if at.same && !older && st.over == nil {
		if !answers || !otherVersion(v.Version, st.Cfg.Version) {
			return st.rerun(ctx, loaded, err)
		}
		from = v.Version // it runs, whatever the link names
	}
	replaces := st.Pending
	st.Pending, st.Ran, st.Switched = "", true, true
	st.Report.From = from
	// Without an answer it is not known what was online: the entry is waited
	// for, by which a person sees that nestbox runs.
	st.WereOnline = []string{reach.EntryShort}
	if answers {
		st.WereOnline = reach.OnlineIn(v)
	}
	inside := st.Cfg.InsideService()
	j, err := st.begin(ctx, from, replaces, !answers && !inside)
	if err != nil {
		return false, err
	}
	if answers {
		taken, err := st.offer(ctx, j)
		if err != nil {
			return false, err
		}
		if taken && inside {
			st.handedOn(j)
			return true, nil
		}
		if taken {
			st.goingOn.Store(true)
			return false, st.Follow(ctx, j.ID)
		}
	}
	if st.HandOver.Pressed() {
		st.cancel(j)
		return false, st.cancelled(j.Stage)
	}
	st.goingOn.Store(true)
	if inside {
		return true, st.leaveToRestart(ctx, j)
	}
	if err := st.drive(ctx, j); err != nil {
		return false, err
	}
	return st.startNew(ctx, j)
}

// Up says whether the system service or a keeper that was started another way
// runs: both are stopped for a switch.
func (st *Change) Up(ctx context.Context) (bool, error) {
	on, err := st.Cfg.Platform.Running(ctx)
	if err != nil {
		return false, fmt.Errorf("asking the system service manager about the system service failed: %w", err)
	}
	if on {
		return true, nil
	}
	return stopping.KeeperRuns(st.Cfg.Layout)
}

// dataOlder says whether the stored data is of an earlier form that this program
// converts, though it is in place already: a database that was lost can come
// back from a copy of before the conversion. What cannot be read is for the
// opening of the database to say.
func (st *Change) dataOlder(ctx context.Context) bool {
	if st.Cfg.Forms == nil {
		return false
	}
	forms, err := st.Cfg.Forms(ctx)
	return err == nil && forms.State == config.DataOlder
}

// leaveToRestart leaves the switch j to the keeper that starts when the system
// service restarts, which ends this process too. Where the restart is not taken
// nobody would take the switch either: it ends.
func (st *Change) leaveToRestart(ctx context.Context, j *switchlog.Journal) error {
	if st.over != nil {
		if err := st.putOver(ctx, j); err != nil {
			st.putBefore(j.To)
			return st.movedOr(err, st.refusal(j.Stage, switchlog.CodeNotRecorded, err))
		}
	}
	if err := st.RestartApart(ctx); err != nil {
		st.cancel(j)
		return st.refusal(j.Stage, switchlog.CodeCancelled, err)
	}
	_ = os.Remove(st.aside()) // the keeper that starts goes by the journal alone
	st.handedOn(j)
	return nil
}

// cancel ends the switch j, of which nothing but placing the program was done
// and which nobody has taken. One that waited before it goes on waiting.
func (st *Change) cancel(j *switchlog.Journal) {
	if st.over != nil {
		st.giveBack(j)
		st.putBefore(j.To)
		return
	}
	j.End(switchlog.OutcomeFailed, switchlog.CodeCancelled, "", st.Cfg.Clock.Now())
	if err := st.record(j); err != nil {
		st.Cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the end of the switch could not be written into the journal")
	}
	st.putBefore(j.To)
}

// rerun is an install of the version that is in place. asked is why the
// running warden did not say its version, nil when it did. ended says that install ends
// here: a package's own supervisor starts the keeper, which goes on with the switch.
func (st *Change) rerun(ctx context.Context, loaded bool, asked error) (ended bool, err error) {
	if loaded && asked != nil {
		st.Cfg.Log.WarnErr("install.running", asked, "the running nestbox version could not be read")
		st.Unread = asked
	}
	st.PlatformStarts = !loaded && st.Cfg.Platform.Supervised() && st.wasSetUp()
	if st.Pending == "" {
		return false, nil
	}
	if st.PlatformStarts {
		j, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
		if err != nil {
			return false, err
		}
		if !st.Registered() {
			if err := st.PlaceDefinition(st.SystemServiceSpec()); err != nil {
				return false, err
			}
		}
		st.Report.From = j.From
		st.leftToPlatform(j)
		st.Report.Stage = switchlog.StageKeeper // also where a keeper had begun to start it
		return true, nil
	}
	st.Ran, st.Switched, st.WereOnline = true, true, []string{reach.EntryShort}
	if !loaded {
		return false, nil // the step of the system service starts the keeper, which goes on
	}
	id := st.Pending
	st.Pending = ""
	if err := st.Cfg.Platform.Restart(context.WithoutCancel(ctx)); err != nil {
		return false, err
	}
	return false, st.Follow(ctx, id)
}

// versionOf is the version whose placed program link names, "" for another
// file.
func (st *Change) versionOf(link string) string {
	v := filepath.Base(filepath.Dir(link))
	if st.Cfg.Layout.NestboxExe(v) != link {
		return ""
	}
	return v
}

func otherVersion(a, b string) bool {
	return releases.ValidVersion(a) && releases.ValidVersion(b) && releases.Compare(a, b) != 0
}

// cancelled is a switch that the user ended at stage, before anything changed.
func (st *Change) cancelled(stage string) error {
	return &outcome.SwitchError{From: st.Report.From, To: st.Cfg.Version, Stage: stage, Code: switchlog.CodeCancelled, Runs: st.Runs()}
}

// beginHandOver begins the part of the switch to version to from which on
// Ctrl+C cancels nothing that has begun: it says that the switch goes on.
func (st *Change) beginHandOver(to string) {
	warn := st.Warn
	st.HandOver = st.Keys.Begin(func() {
		if st.goingOn.Load() {
			fmt.Fprintf(warn, "The switch to nestbox %s goes on; this command ends once it is handed on.\n", to)
		} else {
			fmt.Fprintf(warn, "Cancelling the switch to nestbox %s, unless it has begun already.\n", to)
		}
	})
}

// GoesOn is a switch that goes on after the user has ended this command.
type GoesOn struct{ j *switchlog.Journal }

func (e *GoesOn) Error() string {
	return fmt.Sprintf("The switch to nestbox %s goes on; 'nestbox version' shows the result.", e.j.To)
}

// Leave ends the command beside a switch that goes on.
func (st *Change) Leave(on *GoesOn) error {
	st.result(on.j, "%s", on.Error())
	return nil
}

// refusal is a switch that is refused before anything changed.
func (st *Change) refusal(stage, code string, err error) error {
	return &outcome.SwitchError{From: st.Report.From, To: st.Cfg.Version, Stage: stage, Code: code, Reason: err.Error(), Runs: st.Runs(), Err: err}
}

// Runs says whether the system service runs, for the sentence of a failure.
func (st *Change) Runs() bool {
	on, err := st.Cfg.Platform.Running(context.Background())
	return err == nil && on
}

// begin checks the host, places the program and writes the journal of the
// switch with the first stage that changes something, with this process as its
// driver when own says so. replaces is the switch under way whose place it takes. Beside
// a switch that waits for idle folders the journal is written later (waiting.go).
func (st *Change) begin(ctx context.Context, from, replaces string, own bool) (*switchlog.Journal, error) {
	st.say(switchlog.StageCheck, st.Cfg.Version)
	kind, err := st.checkHost(ctx)
	if st.All.Pressed() {
		return nil, st.cancelled(switchlog.StageCheck)
	}
	if err != nil {
		return nil, err
	}
	// A running warden's sweep deletes the versions that nothing names, and
	// works under this lock: it never comes between the program and the
	// journal that names it.
	release, err := st.LockTarget(ctx)
	if st.All.Pressed() {
		if err == nil {
			release()
		}
		return nil, st.cancelled(switchlog.StageFetch)
	}
	if sw := (*outcome.SwitchError)(nil); errors.As(err, &sw) {
		return nil, err
	}
	if err != nil {
		return nil, st.refusal(switchlog.StageFetch, "", err)
	}
	defer release()
	if err := errors.Join(st.aimed(), st.sameWay(ctx)); err != nil {
		return nil, err
	}
	// Another install may have begun one meanwhile: of two the lock lets the
	// first write its journal, and the second finds it here.
	switch now, err := switchlog.Read(st.Cfg.Layout.SwitchJournal()); {
	case st.over != nil:
		if err := st.stillWaits(); err != nil {
			return nil, err
		}
	case switchlog.ForNow(err):
		return nil, st.refusal(switchlog.StageCheck, switchlog.CodeNotRecorded, err)
	case err == nil && now.UnderWay() && now.ID != replaces && !givesWay(now):
		return nil, st.refusal(switchlog.StageCheck, switchlog.CodeRunning, &switchRuns{now})
	}
	if err := switchlog.CheckLock(st.Cfg.Layout); err != nil {
		return nil, st.refusal(switchlog.StageCheck, logx.CodeOf(err), err)
	}
	st.say(switchlog.StageFetch, st.Cfg.Version)
	now := st.Cfg.Clock.Now()
	id := switchlog.NewID(now, st.Cfg.Version)
	if err := errors.Join(st.Program().KeepBefore(id), st.Program().Place()); err != nil {
		st.putBefore(st.Cfg.Version)
		code := ""
		if errors.Is(err, syscall.ENOSPC) {
			code = switchlog.CodeNoSpace
		}
		return nil, st.refusal(switchlog.StageFetch, code, err)
	}
	j := &switchlog.Journal{ID: id, Caller: switchlog.CallerInstall, Kind: kind, From: from,
		To: st.Cfg.Version, OnFailure: switchlog.OnFailureReport, Extensions: st.Report.Extensions, Claude: st.Along, AskedBy: st.asker(ctx)}
	if st.Target != nil {
		j.ByWay = st.Target.byWay
	}
	stage := switchlog.StageKeeper
	if kind == switchlog.KindConversion {
		stage = switchlog.StageBackup
		old := from
		if old == "" {
			old = "unknown"
		}
		j.Set = switchlog.NewSet(now, old)
	}
	if kind == switchlog.KindRestore {
		stage, j.Set = switchlog.StageBackup, st.back.way.Copy.Name // which only ends the warden
	}
	j.Begin(stage, now)
	if own && st.over == nil {
		self := switchlog.Self(st.Procs())
		j.Driver = &self
	}
	st.restores = kind == switchlog.KindRestore
	if st.back != nil && st.back.handsOff { // before anybody can go on with the switch
		st.tookOut = true
		st.Hand().TakeOut(ctx, j.ID, j.To)
	}
	st.beginHandOver(j.To)
	if st.All.Pressed() {
		st.putBefore(j.To)
		return nil, st.cancelled(switchlog.StageFetch)
	}
	if st.over != nil {
		return j, nil // its journal is written when the other gives way (waiting.go)
	}
	// The warden may have handed its update to the keeper while this program was put in
	// its place: from then on the journal is the keeper's.
	if now, err := switchlog.Read(st.Cfg.Layout.SwitchJournal()); err == nil && now.UnderWay() && now.ID != replaces && !givesWay(now) {
		st.putBefore(j.To)
		return nil, st.refusal(switchlog.StageCheck, switchlog.CodeRunning, &switchRuns{now})
	}
	if err := st.record(j); err != nil {
		st.putBefore(j.To)
		return nil, st.refusal(stage, switchlog.CodeNotRecorded, fmt.Errorf("the journal of the switch could not be written: %w", err))
	}
	return j, nil
}

func (st *Change) record(j *switchlog.Journal) error {
	return switchlog.Write(st.Cfg.Layout.SwitchJournal(), j)
}

// asker is who runs install. Which session it is the warden says; without its
// answer only the kind is known.
func (st *Change) asker(ctx context.Context) *switchlog.Asker {
	switch {
	case st.Cfg.InsideService():
		a := &switchlog.Asker{Type: switchlog.AskedBySession}
		if err := st.whoami(ctx, a); err != nil {
			st.Cfg.Log.WarnErr("switch.asker", logx.Code(err, "asker_unknown"), "the warden did not say which session runs install")
		}
		return a
	case st.Cfg.Terminal:
		return &switchlog.Asker{Type: switchlog.AskedByTerminal}
	}
	return &switchlog.Asker{Type: switchlog.AskedByProgram}
}

// whoami fills in the session of the caller as the warden knows it.
func (st *Change) whoami(ctx context.Context, a *switchlog.Asker) error {
	if st.Cfg.Warden == nil {
		return api.ErrNoWarden
	}
	req, err := api.NewRequest("whoami", "install", nil)
	if err != nil {
		return err
	}
	resp, err := st.Cfg.Warden.Call(ctx, req)
	if err != nil {
		return err
	}
	var me struct {
		ID      string `json:"id"`
		Folder  string `json:"folder"`
		Address string `json:"address"`
	}
	if err := resp.DecodeData(&me); err != nil {
		return err
	}
	a.Folder, a.Session, a.Address = me.Folder, me.ID, me.Address
	return nil
}

// checkHost finds which kind of switch this version needs on this host, and
// refuses one that cannot be made.
func (st *Change) checkHost(ctx context.Context) (kind string, err error) {
	st.back, st.Along = nil, nil
	if inPlace := st.Standing().Version; st.earlier(inPlace) {
		return st.checkBack(ctx, inPlace)
	}
	var forms config.DataForms
	if st.Cfg.Forms != nil {
		if forms, err = st.Cfg.Forms(ctx); err != nil {
			return "", st.refusal(switchlog.StageCheck, "", fmt.Errorf("the forms of the stored data cannot be read: %w", err))
		}
	}
	kind = switchlog.KindRolling
	switch forms.State {
	case config.DataTooNew:
		return "", st.RefuseNewer(forms)
	case config.DataTooOld:
		if forms.Why != "" {
			return "", st.refusal(switchlog.StageCheck, CodeDataTooOld, errors.New(forms.Why))
		}
		first := ""
		if forms.By != "" {
			first = "; install nestbox " + forms.By + " first"
		}
		return "", st.refusal(switchlog.StageCheck, CodeDataTooOld, fmt.Errorf("the stored data is in an earlier form than nestbox %s converts%s%s",
			st.Cfg.Version, formsWords(forms.Forms), first))
	case config.DataOlder:
		kind = switchlog.KindConversion
	}
	if st.Target != nil && len(st.Target.byWay) > 0 {
		kind = switchlog.KindConversion
	}
	if kind == switchlog.KindConversion {
		if err := st.checkSpace(ctx, 0); err != nil {
			return "", err
		}
	}
	rests, err := st.checkExtensions(ctx, nil)
	if err != nil {
		return "", err
	}
	if err := st.BringClaude(ctx, kind == switchlog.KindConversion); err != nil {
		return "", err
	}
	st.nameResting(rests)
	return kind, nil
}

// RefuseNewer refuses data that was written in a later form than this version reads.
func (st *Change) RefuseNewer(forms config.DataForms) error {
	return st.refusal(switchlog.StageCheck, CodeDataTooNew, errors.New(st.tooNewWords(forms)))
}

// tooNewWords say who wrote the data that this version does not read, and the ways out.
func (st *Change) tooNewWords(forms config.DataForms) string {
	who := "a later nestbox"
	if forms.By != "" {
		who = "nestbox " + forms.By
	}
	alone := len(forms.Forms) == 1 && strings.HasSuffix(forms.Forms[0].Name, store.FormatName)
	return fmt.Sprintf("the stored data was written by %s in a later form than nestbox %s reads%s. %s",
		who, st.Cfg.Version, formsWords(forms.Forms), st.WaysOut(forms.By, alone))
}

// ReadsData is the stop of an install that brings no other version and does not read the
// data that is there.
func (st *Change) ReadsData(ctx context.Context) error {
	if st.Cfg.Forms == nil {
		return nil
	}
	forms, err := st.Cfg.Forms(ctx)
	if err != nil || forms.State != config.DataTooNew {
		return nil // what cannot be read is for the opening of the database to say
	}
	words := st.tooNewWords(forms)
	return &outcome.Stop{Code: CodeDataTooNew, Detail: words, Text: "nestbox cannot go on: " + words}
}

// formsWords names the forms that do not fit: " (database 3, it reads 2)".
func formsWords(forms []config.DataForm) string {
	if len(forms) == 0 {
		return ""
	}
	var parts []string
	for _, f := range forms {
		parts = append(parts, fmt.Sprintf("%s %d, it reads %d", f.Name, f.Have, f.Reads))
	}
	return " (" + strings.Join(parts, "; ") + ")"
}

// checkSpace refuses a conversion for which the disk has too little free:
// twice what the copy of the stored data holds, and the Claude Code in use
// once, which the copy keeps on the disk beside a later one; and besides, what is
// still to be fetched.
func (st *Change) checkSpace(ctx context.Context, besides int64) error {
	if st.Cfg.SetSize == nil {
		return nil
	}
	size, err := st.Cfg.SetSize(ctx)
	if err != nil {
		return st.refusal(switchlog.StageCheck, "", fmt.Errorf("the size of the stored data cannot be read: %w", err))
	}
	return st.freeFor(2*size + st.claudeSize() + besides)
}

// freeFor refuses the switch where the disk has less than need free.
func (st *Change) freeFor(need int64) error {
	if need == 0 {
		return nil
	}
	free, err := st.freeSpace()
	if err != nil {
		return st.refusal(switchlog.StageCheck, "", fmt.Errorf("the free space of the disk cannot be read: %w", err))
	}
	if free < need {
		return st.refusal(switchlog.StageCheck, switchlog.CodeNoSpace, fmt.Errorf("nestbox %s needs %s free to install, and %s are free",
			st.Cfg.Version, textfmt.Size(need), textfmt.Size(free)))
	}
	return nil
}

func (st *Change) freeSpace() (int64, error) {
	if st.Cfg.FreeSpace != nil {
		return st.Cfg.FreeSpace(st.Cfg.Layout.Data)
	}
	_, free, err := fsx.Space(st.Cfg.Layout.Data)
	return int64(free), err
}

// claudeSize is the size of the largest Claude Code on this host: which one is
// in use is the database's to say, and they differ by little.
func (st *Change) claudeSize() int64 {
	entries, _ := os.ReadDir(st.Cfg.Layout.ClaudeVersions())
	var size int64
	for _, e := range entries {
		if fi, err := os.Stat(st.Cfg.Layout.ClaudeExe(e.Name())); err == nil {
			size = max(size, fi.Size())
		}
	}
	return size
}

// offer asks the warden to hand the switch to the keeper. It is false without
// an error where the warden or the keeper does not know the request or did not
// answer it, and no keeper took the switch. A refusal is written into the
// journal as its result, but beside a switch that waits (waiting.go). While the warden runs a job that may not be cut
// short, nothing is handed on: the switch goes back to its check, which waits
// for the job's end, and is offered again.
func (st *Change) offer(ctx context.Context, j *switchlog.Journal) (taken bool, err error) {
	req, err := api.NewRequest(OpSwitchBegin, "install", switchArgs{Journal: st.Cfg.Layout.SwitchJournal()})
	if err != nil {
		return false, err
	}
	req.TTY = st.Cfg.Terminal
	began := st.Cfg.Clock.Now()
	stage, waits := j.Stage, ""
	for asked := 1; ; asked++ {
		if st.over != nil {
			if err := st.putOver(ctx, j); err != nil {
				st.putBefore(j.To)
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				return false, st.movedOr(err, st.refusal(j.Stage, switchlog.CodeNotRecorded, err))
			}
		}
		resp, err := st.Cfg.Warden.Call(ctx, req)
		switch {
		case ctx.Err() != nil:
			st.cancelUntaken(j)
			return false, ctx.Err()
		case err != nil:
			// The keeper ends the warden as the first thing it does, which may
			// cut its answer off.
			st.Cfg.Log.WarnErr("switch.begin", logx.Code(err, "no_answer"), "the warden did not answer the request to begin the switch")
			took := st.taken
			if st.over != nil {
				took = st.tookOver
			}
			taken, err := took(ctx, j)
			if ctx.Err() != nil {
				st.cancelUntaken(j)
			} else if errors.Is(err, errMoved) {
				st.putBefore(j.To)
			}
			return taken, err
		case resp.OK && resp.WaitingFor != "":
			if err := st.waitFor(ctx, j, stage, resp.WaitingFor, &waits); err != nil {
				return false, err
			}
			continue
		case resp.OK:
			_ = os.Remove(st.aside())
			return true, nil
		}
		refused := resp.Error
		if refused == nil {
			refused = &api.Error{Message: "the warden refused the switch without a reason"}
		}
		if st.over != nil {
			st.giveBack(j)
		}
		if refused.Code == api.CodeUnknownOp {
			return false, nil
		}
		if refused.Code == api.CodeStarting && st.Cfg.Clock.Now().Sub(began) < api.AnswerWait {
			if err := clock.Sleep(ctx, st.Cfg.Clock, reach.PollInterval); err != nil {
				st.cancel(j)
				return false, err
			}
			if st.HandOver.Pressed() {
				return false, nil // it is cancelled before anything else is done
			}
			continue
		}
		if st.over != nil {
			// The refusal is told, and the journal stays that of the switch that waits.
			// Its keeper refuses one as well when it wrote that journal in the moment
			// it was asked.
			var err error
			if refused.Code == switchlog.CodeRunning {
				if err = st.stillWaits(); err == nil && asked < movedTries {
					continue
				}
			}
			st.putBefore(j.To)
			return false, st.movedOr(err, st.refusal(j.Stage, refused.Code, refused))
		}
		j.End(switchlog.OutcomeFailed, refused.Code, refused.Message, st.Cfg.Clock.Now())
		if now, err := switchlog.Read(st.Cfg.Layout.SwitchJournal()); err == nil && now != nil && now.ID != j.ID {
			// The keeper has put the journal of the one that it drives back: it stays.
		} else if err := st.record(j); err != nil {
			st.Cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the refusal could not be written into the journal")
		}
		st.putBefore(j.To)
		return false, st.refusal(j.Stage, refused.Code, refused)
	}
}

// cancelUntaken ends the switch j where no keeper has taken it, for an install
// that was interrupted while it asked.
func (st *Change) cancelUntaken(j *switchlog.Journal) {
	now, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
	if st.over != nil && (err != nil || now == nil || now.ID != j.ID) {
		st.putBefore(j.To)
		return
	}
	if err == nil && now != nil && now.ID == j.ID && now.Result == nil && now.Driver == nil && now.Stage == j.Stage {
		st.cancel(j)
	}
}

// waitFor puts the switch j, which was to begin with stage, back into its
// check for a moment, since job runs and may not be cut short, and says so
// once. While it stands there nothing takes it up, whatever starts or ends. Beside a
// switch that waits for idle folders the journal is that one's meanwhile.
func (st *Change) waitFor(ctx context.Context, j *switchlog.Journal, stage, job string, said *string) error {
	record := st.record
	if st.over != nil {
		st.giveBack(j)
		record = func(*switchlog.Journal) error { return nil }
	}
	self := switchlog.Self(st.Procs())
	delete(j.Since, stage)
	j.Begin(switchlog.StageCheck, st.Cfg.Clock.Now())
	j.Driver, j.WaitingFor = &self, &switchlog.Waiting{What: job}
	if err := record(j); err != nil {
		return st.unrecorded(j, err)
	}
	if w := stages.Waits(j); w != *said {
		*said = w
		fmt.Fprintln(st.Warn, w)
	}
	if err := clock.Sleep(ctx, st.Cfg.Clock, reach.PollInterval); err != nil {
		st.cancel(j)
		return err
	}
	if st.HandOver.Pressed() {
		st.cancel(j)
		return st.cancelled(switchlog.StageCheck)
	}
	j.Begin(stage, st.Cfg.Clock.Now())
	j.Driver = nil
	if err := record(j); err != nil {
		return st.unrecorded(j, err)
	}
	return nil
}

// unrecorded is a switch whose next step could not be written down: it is not
// begun.
func (st *Change) unrecorded(j *switchlog.Journal, err error) error {
	st.putBefore(j.To)
	return st.refusal(j.Stage, switchlog.CodeNotRecorded, fmt.Errorf("the journal of the switch could not be written: %w", err))
}

// taken waits a moment for a keeper to take the switch j, which nobody drives.
func (st *Change) taken(ctx context.Context, j *switchlog.Journal) (bool, error) {
	_, taken, err := st.untilTaken(ctx, j, takenWait)
	return taken, err
}

// untilTaken reads the journal again until it is not as j holds it, at most for
// within, and returns it as read last, and whether it had changed. A wait that is
// longer than a moment is said.
func (st *Change) untilTaken(ctx context.Context, j *switchlog.Journal, within time.Duration) (now *switchlog.Journal, changed bool, err error) {
	began := st.Cfg.Clock.Now()
	for {
		now, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
		if err != nil {
			return nil, false, err
		}
		if !SameState(now, j) {
			return now, true, nil
		}
		waited := st.Cfg.Clock.Now().Sub(began)
		if waited >= within {
			return now, false, nil
		}
		if waited >= takenWait {
			st.sayWait(j)
		}
		if err := clock.Sleep(ctx, st.Cfg.Clock, followPoll); err != nil {
			return nil, false, err
		}
	}
}

// SameState says whether a and b are the same switch at the same point.
func SameState(a, b *switchlog.Journal) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.ID != b.ID || a.Stage != b.Stage || (a.Result == nil) != (b.Result == nil) || (a.Driver == nil) != (b.Driver == nil) {
		return false
	}
	return a.Driver == nil || a.Driver.PID == b.Driver.PID && a.Driver.Run == b.Driver.Run
}

// drive goes through the stages of the switch j up to the links that name its
// version, and then takes this process out of the journal as the driver. A
// failure before that puts everything back.
func (st *Change) drive(ctx context.Context, j *switchlog.Journal) error {
	st.ByItself = true
	st.say(j.Stage, j.To)
	record := func() error {
		if j.Driver != nil {
			return nil
		}
		self := switchlog.Self(st.Procs())
		j.Driver = &self
		if err := st.record(j); err != nil {
			return fmt.Errorf("the journal of the switch could not be written: %w", err)
		}
		return nil
	}
	if st.over == nil {
		if err := record(); err != nil {
			return st.GoBack(ctx, j, switchlog.CodeNotRecorded, err)
		}
	}
	lock := st.LockTarget
	if j.To != st.Cfg.Version {
		lock = st.Program().LockVersions
	}
	release, err := lock(ctx)
	if err != nil {
		code := ""
		if sw := (*outcome.SwitchError)(nil); errors.As(err, &sw) {
			code, err = sw.Code, errors.New(sw.Reason)
		}
		return st.stays(ctx, j, code, err, func() error { return st.GoBack(ctx, j, code, err) })
	}
	// A warden of a version that does not read the journal may have swept the
	// program away.
	if !FileExists(st.Cfg.Layout.NestboxExe(j.To)) && j.To == st.Cfg.Version {
		err = st.Program().Place()
	}
	if err == nil {
		_, err = st.stopService(ctx)
	}
	if err == nil && st.over != nil {
		// Its keeper has ended: it can no longer write the journal.
		if merr := st.madeWay(); merr != nil {
			release()
			st.putBefore(j.To)
			return merr
		}
		if rerr := record(); rerr != nil {
			release()
			return st.stays(ctx, j, switchlog.CodeNotRecorded, rerr, nil)
		}
	}
	release()
	if err != nil {
		err = fmt.Errorf("stopping nestbox: %w", err)
		return st.stays(ctx, j, "", err, func() error { return st.GoBack(ctx, j, "", err) })
	}
	if j.Kind == switchlog.KindRestore && j.Stage == switchlog.StageBackup {
		if err := st.restore(ctx, j); err != nil {
			return err
		}
	} else if j.Stage == switchlog.StageBackup {
		if err := st.runChild(ctx, j, j.To, switchlog.SaveData); err != nil {
			return st.GoBack(ctx, j, logx.CodeOf(err), err)
		}
		if err := st.nextStage(ctx, j, switchlog.StageConvert); err != nil {
			return st.GoBack(ctx, j, switchlog.CodeNotRecorded, err)
		}
		for _, v := range convertsBy(j) {
			if err := st.runChild(ctx, j, v, switchlog.ConvertData); err != nil {
				return st.GoBack(ctx, j, logx.CodeOf(err), err)
			}
		}
		if err := st.nextStage(ctx, j, switchlog.StageKeeper); err != nil {
			return st.GoBack(ctx, j, switchlog.CodeNotRecorded, err)
		}
	}
	if err := st.Program().MoveLinks(j.To); err != nil {
		if j.Kind == switchlog.KindRestore {
			return st.onwards(ctx, j, switchlog.CodeStartFailed, err)
		}
		return st.GoBack(ctx, j, "", err)
	}
	// The version is in place: from here on nothing is put back.
	st.Program().DropBefore(j.To)
	j.Driver = nil
	if err := st.record(j); err != nil {
		// A keeper waits for a driver that still runs, so this process ends.
		return st.inPlace(j, switchlog.CodeNotRecorded, errors.Join(err, st.startWasUp(ctx)))
	}
	return nil
}

// nextStage writes that stage begins, unless install was interrupted.
func (st *Change) nextStage(ctx context.Context, j *switchlog.Journal, stage string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	next := j.Clone()
	next.Begin(stage, st.Cfg.Clock.Now())
	if err := st.record(next); err != nil {
		return fmt.Errorf("the journal of the switch could not be written: %w", err)
	}
	*j = *next
	st.say(stage, j.To)
	return nil
}

// runChild runs one step of the new version's program. The error of one that
// failed has the code for the journal.
func (st *Change) runChild(ctx context.Context, j *switchlog.Journal, version, what string) error {
	lay := st.Cfg.Layout
	log := st.Cfg.Log.WithCID(j.ID)
	e, err := switchlog.Command{Exe: lay.NestboxExe(version), What: what, Journal: lay.SwitchJournal(), Dir: lay.Data, Env: st.Cfg.Environ,
		Clock: st.Cfg.Clock, Said: func(line string) {
			if line = strings.TrimSpace(line); line != "" {
				log.Info("switch.child", "the new version's program said a line", "command", what, "line", line)
			}
		}}.Run(ctx)
	if e.KillErr != nil {
		log.WarnErr("switch.child", logx.Code(e.KillErr, "kill_failed"), "what the new version's program left running could not be ended", "command", what)
	}
	switch {
	case err != nil: // it did not start
	case e.Why == proc.AtLimit:
		err = fmt.Errorf("it did not end within %d minutes", int(switchlog.ConvertLimit/time.Minute))
	case e.Why != proc.ByItself:
		err = ctx.Err()
	case e.Signal != 0:
		err = fmt.Errorf("it was ended by a signal (%s)", e.Signal)
	case e.Err() != nil && e.Last != "":
		err = errors.New(e.Last)
	default:
		err = e.Err()
	}
	if err != nil {
		err = logx.Code(err, e.Code(err))
		log.Error("switch.child", err, "a step of the switch failed", "command", what)
	}
	return err
}

// stopService stops the system service and waits until nothing of this install
// runs. It asks anew what runs: one that ended by itself a moment ago is started
// again by its manager, unless that is told to stop it; a package's supervisor
// starts it only after install. ran says whether it ran.
func (st *Change) stopService(ctx context.Context) (ran bool, err error) {
	if ran, err = st.Up(ctx); err != nil {
		return false, err
	}
	st.WasUp = st.WasUp || ran
	ps := st.KeeperProcs()
	if ran || st.Registered() && !st.Cfg.Platform.Supervised() {
		st.stopsYet = &ps
		if err := st.Cfg.Platform.Stop(ctx); err != nil {
			return ran, err
		}
	}
	if err := st.Ending().Wait(ctx, ps); err != nil {
		return ran, err
	}
	st.stopsYet = nil
	return ran, nil
}

// Starts of the system service that are refused are tried again: launchd takes
// none for a moment after it has let one go.
const (
	startTries = 5
	startRetry = 200 * time.Millisecond
)

// startUp starts the system service, also where install was interrupted: a stop
// that is still under way is waited for first, since a start beside it starts
// nothing.
func (st *Change) startUp(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	if ps := st.stopsYet; ps != nil {
		st.stopsYet = nil
		if err := st.Ending().Wait(ctx, *ps); err != nil {
			st.Cfg.Log.WarnErr("switch.stop", logx.Code(err, "still_running"), "the system service is started although not everything of it has ended")
		}
	}
	var err error
	for range startTries {
		if err = st.Cfg.Platform.Start(ctx); err == nil {
			return nil
		}
		_ = clock.Sleep(ctx, clock.Real(), startRetry)
	}
	return err
}

// startWasUp starts the system service again where it ran before.
func (st *Change) startWasUp(ctx context.Context) error {
	if !st.WasUp {
		return nil
	}
	return st.startUp(ctx)
}

// GoBack ends a switch that failed before the new version was in place: the
// copy of the stored data is put back, then the result written, and only then
// does the version before start again.
func (st *Change) GoBack(ctx context.Context, j *switchlog.Journal, code string, cause error) error {
	if ctx.Err() != nil {
		code, cause = switchlog.CodeCutOff, errors.New("install was interrupted")
	}
	if code == "" {
		code = switchlog.CodeCutOff
	}
	e := &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: code, Reason: cause.Error(),
		Log: st.Cfg.Layout.InstallLog(), Err: cause}
	st.Cfg.Log.Error("switch.failed", logx.Code(cause, code), "the switch failed; the version before stays", "stage", j.Stage)
	rest := context.WithoutCancel(ctx)
	if j.Kind == switchlog.KindRestore {
		// Nothing of the copy was moved yet, which stays for the next try.
	} else if err := st.putBack(rest, j); err != nil {
		// Without a result the journal keeps every keeper that reads it from
		// starting a warden on data put back in part; it tries again itself.
		st.Cfg.Log.Error("switch.back", logx.Code(err, "put_back_failed"), "the stored data could not be put back whole")
		e.Half, e.Reason = true, strings.TrimRight(e.Reason, ". \n")+"; "+err.Error()
		if readsJournal(j.From) {
			e.Reason = joinReason(e.Reason, st.startWasUp(rest))
		}
		return e
	}
	j.End(switchlog.OutcomeReturned, code, cause.Error(), st.Cfg.Clock.Now())
	if err := st.record(j); err != nil {
		st.Cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the end of the switch could not be written")
	}
	st.putBefore(j.To)
	if err := st.startWasUp(rest); err != nil {
		e.Reason = joinReason(e.Reason, fmt.Errorf("the system service could not be started again: %w", err))
	}
	e.Runs = st.Runs()
	return e
}

func joinReason(reason string, err error) string {
	if err == nil {
		return reason
	}
	return strings.TrimRight(reason, ". \n") + "; " + err.Error()
}

// putBack puts the copy that the switch j made back, or deletes an unfinished
// one, once no other process writes the stored data.
func (st *Change) putBack(ctx context.Context, j *switchlog.Journal) error {
	if j.Set == "" {
		return nil
	}
	lctx, cancel := clock.WithTimeout(ctx, st.Cfg.Clock, stages.Limit)
	defer cancel()
	release, err := switchlog.Lock(lctx, st.Cfg.Clock, st.Cfg.Layout)
	if err != nil && lctx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("another program has worked on it for %s", stopping.Seconds(stages.Limit))
	}
	if err != nil {
		return err
	}
	defer release()
	return switchlog.PutBack(st.Cfg.Layout, j.Set)
}

// inPlace is a failure after which the new version stays in place.
func (st *Change) inPlace(j *switchlog.Journal, code string, err error) error {
	return &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: code, Reason: err.Error(), InPlace: true, Log: st.switchLog(), Err: err}
}

// switchLog is the log of whoever drove the switch.
func (st *Change) switchLog() string {
	if st.ByItself {
		return st.Cfg.Layout.InstallLog()
	}
	return st.Cfg.Layout.KeeperLog()
}

// startNew starts the system service on the new version and reads how the
// switch ends. Where a package's own supervisor starts nestbox, install ends
// here; where the system service is not registered, the step that registers it
// starts it.
func (st *Change) startNew(ctx context.Context, j *switchlog.Journal) (ended bool, err error) {
	switch {
	case !st.WasUp && st.Cfg.Platform.Supervised():
		st.leftToPlatform(j)
		return true, nil
	case !st.WasUp && !st.Registered():
		st.Pending = j.ID
		return false, nil
	}
	if err := st.startUp(ctx); err != nil {
		return false, st.inPlace(j, switchlog.CodeStartFailed, fmt.Errorf("the system service could not be started: %w", err))
	}
	st.ByItself = false // from here on the keeper's log says more
	return false, st.Follow(ctx, j.ID)
}

// Registered says whether the system service has its definition.
func (st *Change) Registered() bool {
	files := st.Cfg.Platform.Files(st.SystemServiceSpec())
	return len(files) > 0 && FileExists(files[0].Path)
}

// wasSetUp says whether an install before got as far as starting nestbox, by what it
// recorded then: the definition alone is there too where that start was refused. Where
// all records are lost the definition says it.
func (st *Change) wasSetUp() bool {
	if _, started, err := entryplace.Row(st.Cfg.Layout, st.Cfg.Reader, sysservice.SpecRow); err == nil && started {
		return true
	}
	_, begun, err := entryplace.Row(st.Cfg.Layout, st.Cfg.Reader, StepCopy)
	return (err != nil || !begun) && st.Registered()
}

// handedOn is the result of an install in a session: the service it runs in
// restarts with the switch.
func (st *Change) handedOn(j *switchlog.Journal) {
	st.result(j, "nestbox %s is in place. The services restart now; 'nestbox version' shows the result.", j.To)
}

// leftToPlatform is the result where a package's own supervisor starts nestbox.
func (st *Change) leftToPlatform(j *switchlog.Journal) {
	st.result(j, "nestbox %s is placed; the switch goes on when nestbox starts.", j.To)
}

// result prints the last line of an install that ends when it hands the switch
// on.
func (st *Change) result(j *switchlog.Journal, format string, a ...any) {
	st.Report.Outcome, st.Report.Stage = outcome.Installed, j.Stage
	st.Report.Message = fmt.Sprintf(format, a...)
	fmt.Fprintln(st.Out, st.Report.Message)
}

// Follow reads the journal until the switch id has ended and says each stage as
// it begins and what it waits for. Ctrl+C ends the following alone (GoesOn).
func (st *Change) Follow(ctx context.Context, id string) error {
	kctx, key := st.Keys.Context(ctx)
	defer key.End()
	on := &switchlog.Journal{To: st.Report.Version}
	since := st.Cfg.Clock.Now()
	var stage stages.Clock
	waits := ""
	for {
		j, err := switchlog.Read(st.Cfg.Layout.SwitchJournal())
		now := st.Cfg.Clock.Now()
		switch {
		case err != nil || j == nil:
			if now.Sub(since) > startLimit {
				return fmt.Errorf("the journal of the switch cannot be read: %w", errors.Join(err, os.ErrNotExist))
			}
		case j.ID != id:
			return st.refusal(switchlog.StageCheck, switchlog.CodeRunning, fmt.Errorf("a switch to nestbox %s took its place", j.To))
		default:
			st.sayStages(j)
			if j.Result != nil {
				return st.ended(j)
			}
			if w := stages.Waits(j); w != waits {
				if waits = w; w != "" {
					fmt.Fprintln(st.Warn, w)
				}
			}
			since = now
			if limit, over := stage.Over(j, now); over {
				err := fmt.Errorf("it has not ended after %s", stopping.Seconds(limit))
				if st.names(j) {
					return st.inPlace(j, switchlog.CodeStartFailed, err)
				}
				return &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Reason: err.Error(), Log: st.switchLog(), Runs: st.Runs(), Err: err}
			}
		}
		if j != nil {
			on = j
		}
		if key.Pressed() || st.HandOver.Pressed() {
			return &GoesOn{on}
		}
		if err := clock.Sleep(kctx, st.Cfg.Clock, followPoll); err != nil && !key.Pressed() {
			return err
		}
	}
}

// names says whether the version of j is in place: the stage is one in which
// it is, and bin/nestbox names it.
func (st *Change) names(j *switchlog.Journal) bool {
	switch j.Stage {
	case switchlog.StageKeeper, switchlog.StageStart, switchlog.StageDone:
		link, err := os.Readlink(st.Cfg.Layout.Bin())
		return err == nil && link == switchlog.Exe(st.Cfg.Layout, j.To)
	}
	return false
}

// ended is what the result of the switch j means for install.
func (st *Change) ended(j *switchlog.Journal) error {
	r := j.Result
	if r.Outcome == switchlog.OutcomeDone {
		st.Program().DropBefore(j.To)
		return nil
	}
	reason := r.Detail
	if reason == "" {
		reason = r.Code
	}
	e := &outcome.SwitchError{From: j.From, To: j.To, Stage: r.Stage, Code: r.Code, Reason: reason, Log: st.switchLog()}
	if r.Outcome == switchlog.OutcomeFailed && st.names(j) {
		e.InPlace = true
		st.Program().DropBefore(j.To)
		return e
	}
	e.Runs = st.Runs()
	st.putBefore(j.To)
	return e
}

// say prints that a stage begins, once for each.
func (st *Change) say(stage, to string) {
	if st.said == nil {
		st.said = map[string]bool{}
	}
	text := stages.Begins[stage]
	if st.restores {
		text = cmp.Or(stages.RestoreBegins[stage], text)
	}
	if st.restores && stage == switchlog.StageBackup {
		text = "" // nothing is copied
	}
	if text != "" && !st.said[stage] {
		fmt.Fprintf(st.Warn, text+"\n", to)
	}
	st.said[stage] = true
}

// sayStages prints each stage that the journal has noted since the last look.
func (st *Change) sayStages(j *switchlog.Journal) {
	for _, s := range []string{switchlog.StageWarden, switchlog.StageServices, switchlog.StageBackup, switchlog.StageConvert,
		switchlog.StageKeeper, switchlog.StageStart} {
		if _, begun := j.Since[s]; begun {
			st.say(s, j.To)
		}
	}
}
