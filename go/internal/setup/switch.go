package setup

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

// DataState is how the data stored on this host stands to the program that is
// installed.
type DataState int

const (
	DataFits   DataState = iota // this program reads it as it is
	DataOlder                   // it is converted first
	DataTooOld                  // it is older than this program converts
	DataTooNew                  // it is in a form later than this program reads
)

// DataForms is what a look at the forms of the stored data found.
type DataForms struct {
	State DataState
	// Forms are those that keep this program from reading the data as it is.
	Forms []DataForm
	// By is, for DataTooOld, the version to install first and, for
	// DataTooNew, the one that wrote the data; "" when it is not known.
	By string
	// Why says, for data that no version converts, what it is and what to do;
	// "" for any other.
	Why string
}

// DataForm is one long-kept format of the stored data: the form it has on this
// host and the highest one this program reads.
type DataForm struct {
	Name        string
	Have, Reads int
}

const (
	// opSwitchBegin is the warden's operation that hands a prepared switch to
	// the keeper.
	opSwitchBegin = "switch_begin"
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
	codeDataTooNew = "data_too_new"
	codeDataTooOld = "data_too_old"
)

// switchArgs are the arguments of opSwitchBegin.
type switchArgs struct {
	Journal string `json:"journal"`
}

// standing is which program bin/nestbox names: the link, the version it is of,
// "" for another file, and whether that is this program.
type standing struct {
	link, version string
	same          bool
}

func (st *state) standing() standing {
	link, err := os.Readlink(st.cfg.Layout.Bin())
	if err != nil {
		return standing{}
	}
	s := standing{link: link, version: st.versionOf(link)}
	if s.version == st.cfg.Version {
		s.same, _ = program.SameContent(st.cfg.Self, link)
	}
	return s
}

// changeVersion brings the host to this version (toThisVersion). An install that
// was killed had stopped the system service: where this one does not get to
// starting it, the version in place is started again.
func (st *state) changeVersion(ctx context.Context) (ended bool, err error) {
	for range movedTries {
		st.over, st.byItself = nil, false
		st.goingOn.Store(false)
		ended, err = st.toThisVersion(ctx)
		if errors.Is(err, errAimed) {
			if err := st.aim(ctx); err != nil {
				return st.startedAgain(ctx, false, err)
			}
			continue
		}
		if !errors.Is(err, errMoved) {
			break
		}
		if st.handOver.Pressed() {
			err = st.cancelled(switchlog.StageCheck)
			break
		}
		st.handOver.End()
	}
	if errors.Is(err, errMoved) || errors.Is(err, errAimed) {
		err = st.refusal(switchlog.StageCheck, switchlog.CodeRunning, err)
	}
	return st.startedAgain(ctx, ended, err)
}

// startedAgain is the end of changeVersion: where err leaves nestbox stopped that an
// install before this one had stopped, the version in place is started again.
func (st *state) startedAgain(ctx context.Context, ended bool, err error) (bool, error) {
	if err == nil || !st.leftDown || !st.registered() || st.runs() {
		return ended, err
	}
	var e *outcome.SwitchError
	is := errors.As(err, &e)
	if is && (e.InPlace || e.Half || e.Onwards || e.Runs) || !is && ctx.Err() == nil {
		return ended, err
	}
	j, jerr := switchlog.Read(st.cfg.Layout.SwitchJournal())
	if (jerr != nil || j.UnderWay()) && !readsJournal(st.standing().version) {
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
func (st *state) toThisVersion(ctx context.Context) (ended bool, err error) {
	defer func() { st.hand().Settle(ctx, st.standing().version, st.tookOut) }()
	defer st.freeClaude()
	before := st.standing()
	cutOff, err := st.settle(ctx, before.same)
	if err != nil {
		return false, err
	}
	at := before
	if cutOff == nil {
		st.settlePrograms()
		at = st.standing() // what was settled can have moved the link
		st.hand().Settle(ctx, at.version, false)
	}
	loaded, err := st.up(ctx)
	if err != nil {
		return false, err
	}
	st.wasUp = loaded || st.leftDown && st.registered()
	if err := st.aimed(); err != nil && cutOff == nil {
		return false, err
	}
	if cutOff != nil {
		return true, st.goOn(ctx, cutOff, loaded)
	}
	if before.same && at.link != before.link {
		// This program was in place, and the switch from it had succeeded.
		j, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
		if err != nil {
			return false, err
		}
		st.report.From, st.report.Version = j.From, j.To
		return true, st.finish(ctx, j, loaded)
	}
	older := (at.same || at.link == "") && st.dataOlder(ctx)
	if at.link == "" && !older {
		return false, nil // no version yet: the first step places this one
	}
	from := at.version
	var v reach.View
	answers := false
	if loaded && st.cfg.Warden != nil {
		v, err = reach.Status(ctx, st.cfg.Warden)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		answers = err == nil
	}
	if at.same && !older && st.over == nil {
		if !answers || !otherVersion(v.Version, st.cfg.Version) {
			return st.rerun(ctx, loaded, err)
		}
		from = v.Version // it runs, whatever the link names
	}
	replaces := st.pending
	st.pending, st.ran, st.switched = "", true, true
	st.report.From = from
	// Without an answer it is not known what was online: the entry is waited
	// for, by which a person sees that nestbox runs.
	st.wereOnline = []string{reach.EntryShort}
	if answers {
		st.wereOnline = reach.OnlineIn(v)
	}
	inside := st.cfg.insideService()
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
			return false, st.follow(ctx, j.ID)
		}
	}
	if st.handOver.Pressed() {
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

// up says whether the system service or a keeper that was started another way
// runs: both are stopped for a switch.
func (st *state) up(ctx context.Context) (bool, error) {
	on, err := st.cfg.Platform.Running(ctx)
	if err != nil {
		return false, fmt.Errorf("asking the system service manager about the system service failed: %w", err)
	}
	if on {
		return true, nil
	}
	return stopping.KeeperRuns(st.cfg.Layout)
}

// dataOlder says whether the stored data is of an earlier form that this program
// converts, though it is in place already: a database that was lost can come
// back from a copy of before the conversion. What cannot be read is for the
// opening of the database to say.
func (st *state) dataOlder(ctx context.Context) bool {
	if st.cfg.Forms == nil {
		return false
	}
	forms, err := st.cfg.Forms(ctx)
	return err == nil && forms.State == DataOlder
}

// leaveToRestart leaves the switch j to the keeper that starts when the system
// service restarts, which ends this process too. Where the restart is not taken
// nobody would take the switch either: it ends.
func (st *state) leaveToRestart(ctx context.Context, j *switchlog.Journal) error {
	if st.over != nil {
		if err := st.putOver(ctx, j); err != nil {
			st.putBefore(j.To)
			return st.movedOr(err, st.refusal(j.Stage, switchlog.CodeNotRecorded, err))
		}
	}
	if err := st.restartApart(ctx); err != nil {
		st.cancel(j)
		return st.refusal(j.Stage, switchlog.CodeCancelled, err)
	}
	_ = os.Remove(st.aside()) // the keeper that starts goes by the journal alone
	st.handedOn(j)
	return nil
}

// cancel ends the switch j, of which nothing but placing the program was done
// and which nobody has taken. One that waited before it goes on waiting.
func (st *state) cancel(j *switchlog.Journal) {
	if st.over != nil {
		st.giveBack(j)
		st.putBefore(j.To)
		return
	}
	j.End(switchlog.OutcomeFailed, switchlog.CodeCancelled, "", st.cfg.Clock.Now())
	if err := st.record(j); err != nil {
		st.cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the end of the switch could not be written into the journal")
	}
	st.putBefore(j.To)
}

// rerun is an install of the version that is in place. asked is why the
// running warden did not say its version, nil when it did. ended says that install ends
// here: a package's own supervisor starts the keeper, which goes on with the switch.
func (st *state) rerun(ctx context.Context, loaded bool, asked error) (ended bool, err error) {
	if loaded && asked != nil {
		st.cfg.Log.WarnErr("install.running", asked, "the running nestbox version could not be read")
		st.unread = asked
	}
	st.platformStarts = !loaded && st.cfg.Platform.Supervised() && st.wasSetUp()
	if st.pending == "" {
		return false, nil
	}
	if st.platformStarts {
		j, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
		if err != nil {
			return false, err
		}
		if !st.registered() {
			if err := st.placeDefinition(st.systemServiceSpec()); err != nil {
				return false, err
			}
		}
		st.report.From = j.From
		st.leftToPlatform(j)
		st.report.Stage = switchlog.StageKeeper // also where a keeper had begun to start it
		return true, nil
	}
	st.ran, st.switched, st.wereOnline = true, true, []string{reach.EntryShort}
	if !loaded {
		return false, nil // the step of the system service starts the keeper, which goes on
	}
	id := st.pending
	st.pending = ""
	if err := st.cfg.Platform.Restart(context.WithoutCancel(ctx)); err != nil {
		return false, err
	}
	return false, st.follow(ctx, id)
}

// versionOf is the version whose placed program link names, "" for another
// file.
func (st *state) versionOf(link string) string {
	v := filepath.Base(filepath.Dir(link))
	if st.cfg.Layout.NestboxExe(v) != link {
		return ""
	}
	return v
}

func otherVersion(a, b string) bool {
	return releases.ValidVersion(a) && releases.ValidVersion(b) && releases.Compare(a, b) != 0
}

// cancelled is a switch that the user ended at stage, before anything changed.
func (st *state) cancelled(stage string) error {
	return &outcome.SwitchError{From: st.report.From, To: st.cfg.Version, Stage: stage, Code: switchlog.CodeCancelled, Runs: st.runs()}
}

// beginHandOver begins the part of the switch to version to from which on
// Ctrl+C cancels nothing that has begun: it says that the switch goes on.
func (st *state) beginHandOver(to string) {
	warn := st.warn
	st.handOver = st.keys.Begin(func() {
		if st.goingOn.Load() {
			fmt.Fprintf(warn, "The switch to nestbox %s goes on; this command ends once it is handed on.\n", to)
		} else {
			fmt.Fprintf(warn, "Cancelling the switch to nestbox %s, unless it has begun already.\n", to)
		}
	})
}

// goesOn is a switch that goes on after the user has ended this command.
type goesOn struct{ j *switchlog.Journal }

func (e *goesOn) Error() string {
	return fmt.Sprintf("The switch to nestbox %s goes on; 'nestbox version' shows the result.", e.j.To)
}

// leave ends the command beside a switch that goes on.
func (st *state) leave(on *goesOn) error {
	st.result(on.j, "%s", on.Error())
	return nil
}

// refusal is a switch that is refused before anything changed.
func (st *state) refusal(stage, code string, err error) error {
	return &outcome.SwitchError{From: st.report.From, To: st.cfg.Version, Stage: stage, Code: code, Reason: err.Error(), Runs: st.runs(), Err: err}
}

// runs says whether the system service runs, for the sentence of a failure.
func (st *state) runs() bool {
	on, err := st.cfg.Platform.Running(context.Background())
	return err == nil && on
}

// begin checks the host, places the program and writes the journal of the
// switch with the first stage that changes something, with this process as its
// driver when own says so. replaces is the switch under way whose place it takes. Beside
// a switch that waits for idle folders the journal is written later (waiting.go).
func (st *state) begin(ctx context.Context, from, replaces string, own bool) (*switchlog.Journal, error) {
	st.say(switchlog.StageCheck, st.cfg.Version)
	kind, err := st.checkHost(ctx)
	if st.all.Pressed() {
		return nil, st.cancelled(switchlog.StageCheck)
	}
	if err != nil {
		return nil, err
	}
	// A running warden's sweep deletes the versions that nothing names, and
	// works under this lock: it never comes between the program and the
	// journal that names it.
	release, err := st.lockTarget(ctx)
	if st.all.Pressed() {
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
	switch now, err := switchlog.Read(st.cfg.Layout.SwitchJournal()); {
	case st.over != nil:
		if err := st.stillWaits(); err != nil {
			return nil, err
		}
	case switchlog.ForNow(err):
		return nil, st.refusal(switchlog.StageCheck, switchlog.CodeNotRecorded, err)
	case err == nil && now.UnderWay() && now.ID != replaces && !givesWay(now):
		return nil, st.refusal(switchlog.StageCheck, switchlog.CodeRunning, &switchRuns{now})
	}
	if err := switchlog.CheckLock(st.cfg.Layout); err != nil {
		return nil, st.refusal(switchlog.StageCheck, logx.CodeOf(err), err)
	}
	st.say(switchlog.StageFetch, st.cfg.Version)
	now := st.cfg.Clock.Now()
	id := switchlog.NewID(now, st.cfg.Version)
	if err := errors.Join(st.program().KeepBefore(id), st.program().Place()); err != nil {
		st.putBefore(st.cfg.Version)
		code := ""
		if errors.Is(err, syscall.ENOSPC) {
			code = switchlog.CodeNoSpace
		}
		return nil, st.refusal(switchlog.StageFetch, code, err)
	}
	j := &switchlog.Journal{ID: id, Caller: switchlog.CallerInstall, Kind: kind, From: from,
		To: st.cfg.Version, OnFailure: switchlog.OnFailureReport, Extensions: st.report.Extensions, Claude: st.along, AskedBy: st.asker(ctx)}
	if st.target != nil {
		j.ByWay = st.target.byWay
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
		self := switchlog.Self(st.procs())
		j.Driver = &self
	}
	st.restores = kind == switchlog.KindRestore
	if st.back != nil && st.back.handsOff { // before anybody can go on with the switch
		st.tookOut = true
		st.hand().TakeOut(ctx, j.ID, j.To)
	}
	st.beginHandOver(j.To)
	if st.all.Pressed() {
		st.putBefore(j.To)
		return nil, st.cancelled(switchlog.StageFetch)
	}
	if st.over != nil {
		return j, nil // its journal is written when the other gives way (waiting.go)
	}
	// The warden may have handed its update to the keeper while this program was put in
	// its place: from then on the journal is the keeper's.
	if now, err := switchlog.Read(st.cfg.Layout.SwitchJournal()); err == nil && now.UnderWay() && now.ID != replaces && !givesWay(now) {
		st.putBefore(j.To)
		return nil, st.refusal(switchlog.StageCheck, switchlog.CodeRunning, &switchRuns{now})
	}
	if err := st.record(j); err != nil {
		st.putBefore(j.To)
		return nil, st.refusal(stage, switchlog.CodeNotRecorded, fmt.Errorf("the journal of the switch could not be written: %w", err))
	}
	return j, nil
}

func (st *state) record(j *switchlog.Journal) error {
	return switchlog.Write(st.cfg.Layout.SwitchJournal(), j)
}

// asker is who runs install. Which session it is the warden says; without its
// answer only the kind is known.
func (st *state) asker(ctx context.Context) *switchlog.Asker {
	switch {
	case st.cfg.insideService():
		a := &switchlog.Asker{Type: switchlog.AskedBySession}
		if err := st.whoami(ctx, a); err != nil {
			st.cfg.Log.WarnErr("switch.asker", logx.Code(err, "asker_unknown"), "the warden did not say which session runs install")
		}
		return a
	case st.cfg.Terminal:
		return &switchlog.Asker{Type: switchlog.AskedByTerminal}
	}
	return &switchlog.Asker{Type: switchlog.AskedByProgram}
}

// whoami fills in the session of the caller as the warden knows it.
func (st *state) whoami(ctx context.Context, a *switchlog.Asker) error {
	if st.cfg.Warden == nil {
		return api.ErrNoWarden
	}
	req, err := api.NewRequest("whoami", "install", nil)
	if err != nil {
		return err
	}
	resp, err := st.cfg.Warden.Call(ctx, req)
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

// ExtensionsUnread: the records of the extensions cannot be read, so that none can be
// checked, which stops no install.
type ExtensionsUnread struct{ Err error }

func (e *ExtensionsUnread) Error() string { return e.Err.Error() }
func (e *ExtensionsUnread) Unwrap() error { return e.Err }

// checkHost finds which kind of switch this version needs on this host, and
// refuses one that cannot be made.
func (st *state) checkHost(ctx context.Context) (kind string, err error) {
	st.back, st.along = nil, nil
	if inPlace := st.standing().version; st.earlier(inPlace) {
		return st.checkBack(ctx, inPlace)
	}
	var forms DataForms
	if st.cfg.Forms != nil {
		if forms, err = st.cfg.Forms(ctx); err != nil {
			return "", st.refusal(switchlog.StageCheck, "", fmt.Errorf("the forms of the stored data cannot be read: %w", err))
		}
	}
	kind = switchlog.KindRolling
	switch forms.State {
	case DataTooNew:
		return "", st.dataTooNew(forms)
	case DataTooOld:
		if forms.Why != "" {
			return "", st.refusal(switchlog.StageCheck, codeDataTooOld, errors.New(forms.Why))
		}
		first := ""
		if forms.By != "" {
			first = "; install nestbox " + forms.By + " first"
		}
		return "", st.refusal(switchlog.StageCheck, codeDataTooOld, fmt.Errorf("the stored data is in an earlier form than nestbox %s converts%s%s",
			st.cfg.Version, formsWords(forms.Forms), first))
	case DataOlder:
		kind = switchlog.KindConversion
	}
	if st.target != nil && len(st.target.byWay) > 0 {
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
	if err := st.bringClaude(ctx, kind == switchlog.KindConversion); err != nil {
		return "", err
	}
	st.nameResting(rests)
	return kind, nil
}

// dataTooNew refuses data that was written in a later form than this version reads.
func (st *state) dataTooNew(forms DataForms) error {
	return st.refusal(switchlog.StageCheck, codeDataTooNew, errors.New(st.tooNewWords(forms)))
}

// tooNewWords say who wrote the data that this version does not read, and the ways out.
func (st *state) tooNewWords(forms DataForms) string {
	who := "a later nestbox"
	if forms.By != "" {
		who = "nestbox " + forms.By
	}
	alone := len(forms.Forms) == 1 && strings.HasSuffix(forms.Forms[0].Name, store.FormatName)
	return fmt.Sprintf("the stored data was written by %s in a later form than nestbox %s reads%s. %s",
		who, st.cfg.Version, formsWords(forms.Forms), st.waysOut(forms.By, alone))
}

// readsData is the stop of an install that brings no other version and does not read the
// data that is there.
func (st *state) readsData(ctx context.Context) error {
	if st.cfg.Forms == nil {
		return nil
	}
	forms, err := st.cfg.Forms(ctx)
	if err != nil || forms.State != DataTooNew {
		return nil // what cannot be read is for the opening of the database to say
	}
	words := st.tooNewWords(forms)
	return &outcome.Stop{Code: codeDataTooNew, Detail: words, Text: "nestbox cannot go on: " + words}
}

// formsWords names the forms that do not fit: " (database 3, it reads 2)".
func formsWords(forms []DataForm) string {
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
func (st *state) checkSpace(ctx context.Context, besides int64) error {
	if st.cfg.SetSize == nil {
		return nil
	}
	size, err := st.cfg.SetSize(ctx)
	if err != nil {
		return st.refusal(switchlog.StageCheck, "", fmt.Errorf("the size of the stored data cannot be read: %w", err))
	}
	return st.freeFor(2*size + st.claudeSize() + besides)
}

// freeFor refuses the switch where the disk has less than need free.
func (st *state) freeFor(need int64) error {
	if need == 0 {
		return nil
	}
	free, err := st.freeSpace()
	if err != nil {
		return st.refusal(switchlog.StageCheck, "", fmt.Errorf("the free space of the disk cannot be read: %w", err))
	}
	if free < need {
		return st.refusal(switchlog.StageCheck, switchlog.CodeNoSpace, fmt.Errorf("nestbox %s needs %s free to install, and %s are free",
			st.cfg.Version, textfmt.Size(need), textfmt.Size(free)))
	}
	return nil
}

func (st *state) freeSpace() (int64, error) {
	if st.cfg.FreeSpace != nil {
		return st.cfg.FreeSpace(st.cfg.Layout.Data)
	}
	_, free, err := fsx.Space(st.cfg.Layout.Data)
	return int64(free), err
}

// claudeSize is the size of the largest Claude Code on this host: which one is
// in use is the database's to say, and they differ by little.
func (st *state) claudeSize() int64 {
	entries, _ := os.ReadDir(st.cfg.Layout.ClaudeVersions())
	var size int64
	for _, e := range entries {
		if fi, err := os.Stat(st.cfg.Layout.ClaudeExe(e.Name())); err == nil {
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
func (st *state) offer(ctx context.Context, j *switchlog.Journal) (taken bool, err error) {
	req, err := api.NewRequest(opSwitchBegin, "install", switchArgs{Journal: st.cfg.Layout.SwitchJournal()})
	if err != nil {
		return false, err
	}
	req.TTY = st.cfg.Terminal
	began := st.cfg.Clock.Now()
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
		resp, err := st.cfg.Warden.Call(ctx, req)
		switch {
		case ctx.Err() != nil:
			st.cancelUntaken(j)
			return false, ctx.Err()
		case err != nil:
			// The keeper ends the warden as the first thing it does, which may
			// cut its answer off.
			st.cfg.Log.WarnErr("switch.begin", logx.Code(err, "no_answer"), "the warden did not answer the request to begin the switch")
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
		if refused.Code == api.CodeStarting && st.cfg.Clock.Now().Sub(began) < api.AnswerWait {
			if err := clock.Sleep(ctx, st.cfg.Clock, reach.PollInterval); err != nil {
				st.cancel(j)
				return false, err
			}
			if st.handOver.Pressed() {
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
		j.End(switchlog.OutcomeFailed, refused.Code, refused.Message, st.cfg.Clock.Now())
		if now, err := switchlog.Read(st.cfg.Layout.SwitchJournal()); err == nil && now != nil && now.ID != j.ID {
			// The keeper has put the journal of the one that it drives back: it stays.
		} else if err := st.record(j); err != nil {
			st.cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the refusal could not be written into the journal")
		}
		st.putBefore(j.To)
		return false, st.refusal(j.Stage, refused.Code, refused)
	}
}

// cancelUntaken ends the switch j where no keeper has taken it, for an install
// that was interrupted while it asked.
func (st *state) cancelUntaken(j *switchlog.Journal) {
	now, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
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
func (st *state) waitFor(ctx context.Context, j *switchlog.Journal, stage, job string, said *string) error {
	record := st.record
	if st.over != nil {
		st.giveBack(j)
		record = func(*switchlog.Journal) error { return nil }
	}
	self := switchlog.Self(st.procs())
	delete(j.Since, stage)
	j.Begin(switchlog.StageCheck, st.cfg.Clock.Now())
	j.Driver, j.WaitingFor = &self, &switchlog.Waiting{What: job}
	if err := record(j); err != nil {
		return st.unrecorded(j, err)
	}
	if w := stages.Waits(j); w != *said {
		*said = w
		fmt.Fprintln(st.warn, w)
	}
	if err := clock.Sleep(ctx, st.cfg.Clock, reach.PollInterval); err != nil {
		st.cancel(j)
		return err
	}
	if st.handOver.Pressed() {
		st.cancel(j)
		return st.cancelled(switchlog.StageCheck)
	}
	j.Begin(stage, st.cfg.Clock.Now())
	j.Driver = nil
	if err := record(j); err != nil {
		return st.unrecorded(j, err)
	}
	return nil
}

// unrecorded is a switch whose next step could not be written down: it is not
// begun.
func (st *state) unrecorded(j *switchlog.Journal, err error) error {
	st.putBefore(j.To)
	return st.refusal(j.Stage, switchlog.CodeNotRecorded, fmt.Errorf("the journal of the switch could not be written: %w", err))
}

// taken waits a moment for a keeper to take the switch j, which nobody drives.
func (st *state) taken(ctx context.Context, j *switchlog.Journal) (bool, error) {
	_, taken, err := st.untilTaken(ctx, j, takenWait)
	return taken, err
}

// untilTaken reads the journal again until it is not as j holds it, at most for
// within, and returns it as read last, and whether it had changed. A wait that is
// longer than a moment is said.
func (st *state) untilTaken(ctx context.Context, j *switchlog.Journal, within time.Duration) (now *switchlog.Journal, changed bool, err error) {
	began := st.cfg.Clock.Now()
	for {
		now, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
		if err != nil {
			return nil, false, err
		}
		if !sameState(now, j) {
			return now, true, nil
		}
		waited := st.cfg.Clock.Now().Sub(began)
		if waited >= within {
			return now, false, nil
		}
		if waited >= takenWait {
			st.sayWait(j)
		}
		if err := clock.Sleep(ctx, st.cfg.Clock, followPoll); err != nil {
			return nil, false, err
		}
	}
}

// sameState says whether a and b are the same switch at the same point.
func sameState(a, b *switchlog.Journal) bool {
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
func (st *state) drive(ctx context.Context, j *switchlog.Journal) error {
	st.byItself = true
	st.say(j.Stage, j.To)
	record := func() error {
		if j.Driver != nil {
			return nil
		}
		self := switchlog.Self(st.procs())
		j.Driver = &self
		if err := st.record(j); err != nil {
			return fmt.Errorf("the journal of the switch could not be written: %w", err)
		}
		return nil
	}
	if st.over == nil {
		if err := record(); err != nil {
			return st.goBack(ctx, j, switchlog.CodeNotRecorded, err)
		}
	}
	lock := st.lockTarget
	if j.To != st.cfg.Version {
		lock = st.program().LockVersions
	}
	release, err := lock(ctx)
	if err != nil {
		code := ""
		if sw := (*outcome.SwitchError)(nil); errors.As(err, &sw) {
			code, err = sw.Code, errors.New(sw.Reason)
		}
		return st.stays(ctx, j, code, err, func() error { return st.goBack(ctx, j, code, err) })
	}
	// A warden of a version that does not read the journal may have swept the
	// program away.
	if !fileExists(st.cfg.Layout.NestboxExe(j.To)) && j.To == st.cfg.Version {
		err = st.program().Place()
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
		return st.stays(ctx, j, "", err, func() error { return st.goBack(ctx, j, "", err) })
	}
	if j.Kind == switchlog.KindRestore && j.Stage == switchlog.StageBackup {
		if err := st.restore(ctx, j); err != nil {
			return err
		}
	} else if j.Stage == switchlog.StageBackup {
		if err := st.runChild(ctx, j, j.To, switchlog.SaveData); err != nil {
			return st.goBack(ctx, j, logx.CodeOf(err), err)
		}
		if err := st.nextStage(ctx, j, switchlog.StageConvert); err != nil {
			return st.goBack(ctx, j, switchlog.CodeNotRecorded, err)
		}
		for _, v := range convertsBy(j) {
			if err := st.runChild(ctx, j, v, switchlog.ConvertData); err != nil {
				return st.goBack(ctx, j, logx.CodeOf(err), err)
			}
		}
		if err := st.nextStage(ctx, j, switchlog.StageKeeper); err != nil {
			return st.goBack(ctx, j, switchlog.CodeNotRecorded, err)
		}
	}
	if err := st.program().MoveLinks(j.To); err != nil {
		if j.Kind == switchlog.KindRestore {
			return st.onwards(ctx, j, switchlog.CodeStartFailed, err)
		}
		return st.goBack(ctx, j, "", err)
	}
	// The version is in place: from here on nothing is put back.
	st.program().DropBefore(j.To)
	j.Driver = nil
	if err := st.record(j); err != nil {
		// A keeper waits for a driver that still runs, so this process ends.
		return st.inPlace(j, switchlog.CodeNotRecorded, errors.Join(err, st.startWasUp(ctx)))
	}
	return nil
}

// nextStage writes that stage begins, unless install was interrupted.
func (st *state) nextStage(ctx context.Context, j *switchlog.Journal, stage string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	next := j.Clone()
	next.Begin(stage, st.cfg.Clock.Now())
	if err := st.record(next); err != nil {
		return fmt.Errorf("the journal of the switch could not be written: %w", err)
	}
	*j = *next
	st.say(stage, j.To)
	return nil
}

// runChild runs one step of the new version's program. The error of one that
// failed has the code for the journal.
func (st *state) runChild(ctx context.Context, j *switchlog.Journal, version, what string) error {
	lay := st.cfg.Layout
	log := st.cfg.Log.WithCID(j.ID)
	e, err := switchlog.Command{Exe: lay.NestboxExe(version), What: what, Journal: lay.SwitchJournal(), Dir: lay.Data, Env: st.cfg.Environ,
		Clock: st.cfg.Clock, Said: func(line string) {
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
func (st *state) stopService(ctx context.Context) (ran bool, err error) {
	if ran, err = st.up(ctx); err != nil {
		return false, err
	}
	st.wasUp = st.wasUp || ran
	ps := st.keeperProcs()
	if ran || st.registered() && !st.cfg.Platform.Supervised() {
		st.stopsYet = &ps
		if err := st.cfg.Platform.Stop(ctx); err != nil {
			return ran, err
		}
	}
	if err := st.ending().Wait(ctx, ps); err != nil {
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
func (st *state) startUp(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	if ps := st.stopsYet; ps != nil {
		st.stopsYet = nil
		if err := st.ending().Wait(ctx, *ps); err != nil {
			st.cfg.Log.WarnErr("switch.stop", logx.Code(err, "still_running"), "the system service is started although not everything of it has ended")
		}
	}
	var err error
	for range startTries {
		if err = st.cfg.Platform.Start(ctx); err == nil {
			return nil
		}
		_ = clock.Sleep(ctx, clock.Real(), startRetry)
	}
	return err
}

// startWasUp starts the system service again where it ran before.
func (st *state) startWasUp(ctx context.Context) error {
	if !st.wasUp {
		return nil
	}
	return st.startUp(ctx)
}

// goBack ends a switch that failed before the new version was in place: the
// copy of the stored data is put back, then the result written, and only then
// does the version before start again.
func (st *state) goBack(ctx context.Context, j *switchlog.Journal, code string, cause error) error {
	if ctx.Err() != nil {
		code, cause = switchlog.CodeCutOff, errors.New("install was interrupted")
	}
	if code == "" {
		code = switchlog.CodeCutOff
	}
	e := &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: code, Reason: cause.Error(),
		Log: st.cfg.Layout.InstallLog(), Err: cause}
	st.cfg.Log.Error("switch.failed", logx.Code(cause, code), "the switch failed; the version before stays", "stage", j.Stage)
	rest := context.WithoutCancel(ctx)
	if j.Kind == switchlog.KindRestore {
		// Nothing of the copy was moved yet, which stays for the next try.
	} else if err := st.putBack(rest, j); err != nil {
		// Without a result the journal keeps every keeper that reads it from
		// starting a warden on data put back in part; it tries again itself.
		st.cfg.Log.Error("switch.back", logx.Code(err, "put_back_failed"), "the stored data could not be put back whole")
		e.Half, e.Reason = true, strings.TrimRight(e.Reason, ". \n")+"; "+err.Error()
		if readsJournal(j.From) {
			e.Reason = joinReason(e.Reason, st.startWasUp(rest))
		}
		return e
	}
	j.End(switchlog.OutcomeReturned, code, cause.Error(), st.cfg.Clock.Now())
	if err := st.record(j); err != nil {
		st.cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the end of the switch could not be written")
	}
	st.putBefore(j.To)
	if err := st.startWasUp(rest); err != nil {
		e.Reason = joinReason(e.Reason, fmt.Errorf("the system service could not be started again: %w", err))
	}
	e.Runs = st.runs()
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
func (st *state) putBack(ctx context.Context, j *switchlog.Journal) error {
	if j.Set == "" {
		return nil
	}
	lctx, cancel := clock.WithTimeout(ctx, st.cfg.Clock, stages.Limit)
	defer cancel()
	release, err := switchlog.Lock(lctx, st.cfg.Clock, st.cfg.Layout)
	if err != nil && lctx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("another program has worked on it for %s", stopping.Seconds(stages.Limit))
	}
	if err != nil {
		return err
	}
	defer release()
	return switchlog.PutBack(st.cfg.Layout, j.Set)
}

// inPlace is a failure after which the new version stays in place.
func (st *state) inPlace(j *switchlog.Journal, code string, err error) error {
	return &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: code, Reason: err.Error(), InPlace: true, Log: st.switchLog(), Err: err}
}

// switchLog is the log of whoever drove the switch.
func (st *state) switchLog() string {
	if st.byItself {
		return st.cfg.Layout.InstallLog()
	}
	return st.cfg.Layout.KeeperLog()
}

// startNew starts the system service on the new version and reads how the
// switch ends. Where a package's own supervisor starts nestbox, install ends
// here; where the system service is not registered, the step that registers it
// starts it.
func (st *state) startNew(ctx context.Context, j *switchlog.Journal) (ended bool, err error) {
	switch {
	case !st.wasUp && st.cfg.Platform.Supervised():
		st.leftToPlatform(j)
		return true, nil
	case !st.wasUp && !st.registered():
		st.pending = j.ID
		return false, nil
	}
	if err := st.startUp(ctx); err != nil {
		return false, st.inPlace(j, switchlog.CodeStartFailed, fmt.Errorf("the system service could not be started: %w", err))
	}
	st.byItself = false // from here on the keeper's log says more
	return false, st.follow(ctx, j.ID)
}

// registered says whether the system service has its definition.
func (st *state) registered() bool {
	files := st.cfg.Platform.Files(st.systemServiceSpec())
	return len(files) > 0 && fileExists(files[0].Path)
}

// wasSetUp says whether an install before got as far as starting nestbox, by what it
// recorded then: the definition alone is there too where that start was refused. Where
// all records are lost the definition says it.
func (st *state) wasSetUp() bool {
	if _, started, err := entryplace.Row(st.cfg.Layout, st.cfg.Reader, sysservice.SpecRow); err == nil && started {
		return true
	}
	_, begun, err := entryplace.Row(st.cfg.Layout, st.cfg.Reader, stepCopy)
	return (err != nil || !begun) && st.registered()
}

// handedOn is the result of an install in a session: the service it runs in
// restarts with the switch.
func (st *state) handedOn(j *switchlog.Journal) {
	st.result(j, "nestbox %s is in place. The services restart now; 'nestbox version' shows the result.", j.To)
}

// leftToPlatform is the result where a package's own supervisor starts nestbox.
func (st *state) leftToPlatform(j *switchlog.Journal) {
	st.result(j, "nestbox %s is placed; the switch goes on when nestbox starts.", j.To)
}

// result prints the last line of an install that ends when it hands the switch
// on.
func (st *state) result(j *switchlog.Journal, format string, a ...any) {
	st.report.Outcome, st.report.Stage = outcome.Installed, j.Stage
	st.report.Message = fmt.Sprintf(format, a...)
	fmt.Fprintln(st.out, st.report.Message)
}

// follow reads the journal until the switch id has ended and says each stage as
// it begins and what it waits for. Ctrl+C ends the following alone (goesOn).
func (st *state) follow(ctx context.Context, id string) error {
	kctx, key := st.keys.Context(ctx)
	defer key.End()
	on := &switchlog.Journal{To: st.report.Version}
	since := st.cfg.Clock.Now()
	var stage stages.Clock
	waits := ""
	for {
		j, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
		now := st.cfg.Clock.Now()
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
					fmt.Fprintln(st.warn, w)
				}
			}
			since = now
			if limit, over := stage.Over(j, now); over {
				err := fmt.Errorf("it has not ended after %s", stopping.Seconds(limit))
				if st.names(j) {
					return st.inPlace(j, switchlog.CodeStartFailed, err)
				}
				return &outcome.SwitchError{From: j.From, To: j.To, Stage: j.Stage, Reason: err.Error(), Log: st.switchLog(), Runs: st.runs(), Err: err}
			}
		}
		if j != nil {
			on = j
		}
		if key.Pressed() || st.handOver.Pressed() {
			return &goesOn{on}
		}
		if err := clock.Sleep(kctx, st.cfg.Clock, followPoll); err != nil && !key.Pressed() {
			return err
		}
	}
}

// names says whether the version of j is in place: the stage is one in which
// it is, and bin/nestbox names it.
func (st *state) names(j *switchlog.Journal) bool {
	switch j.Stage {
	case switchlog.StageKeeper, switchlog.StageStart, switchlog.StageDone:
		link, err := os.Readlink(st.cfg.Layout.Bin())
		return err == nil && link == switchlog.Exe(st.cfg.Layout, j.To)
	}
	return false
}

// ended is what the result of the switch j means for install.
func (st *state) ended(j *switchlog.Journal) error {
	r := j.Result
	if r.Outcome == switchlog.OutcomeDone {
		st.program().DropBefore(j.To)
		return nil
	}
	reason := r.Detail
	if reason == "" {
		reason = r.Code
	}
	e := &outcome.SwitchError{From: j.From, To: j.To, Stage: r.Stage, Code: r.Code, Reason: reason, Log: st.switchLog()}
	if r.Outcome == switchlog.OutcomeFailed && st.names(j) {
		e.InPlace = true
		st.program().DropBefore(j.To)
		return e
	}
	e.Runs = st.runs()
	st.putBefore(j.To)
	return e
}

// say prints that a stage begins, once for each.
func (st *state) say(stage, to string) {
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
		fmt.Fprintf(st.warn, text+"\n", to)
	}
	st.said[stage] = true
}

// sayStages prints each stage that the journal has noted since the last look.
func (st *state) sayStages(j *switchlog.Journal) {
	for _, s := range []string{switchlog.StageWarden, switchlog.StageServices, switchlog.StageBackup, switchlog.StageConvert,
		switchlog.StageKeeper, switchlog.StageStart} {
		if _, begun := j.Since[s]; begun {
			st.say(s, j.To)
		}
	}
}
