package setup

import (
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
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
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
	// takenWait is how long a switch that nobody drives, beside a keeper that
	// runs, is left to that keeper.
	takenWait = 5 * time.Second
	// stageSlack is what a stage may take beyond the limits of its own work
	// before install says that it does not end.
	stageSlack = 2 * time.Minute
	// startLimit is the same for a stage in which the program changes.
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

// changeVersion settles a switch that was cut off and then, where the host has
// or runs another version than this program, switches to this one. ended says
// that install ends here, the switch being handed on or gone on with.
func (st *state) changeVersion(ctx context.Context) (ended bool, err error) {
	lay := st.cfg.Layout
	link, err := os.Readlink(lay.Bin())
	if err != nil {
		return false, nil // no version yet: the first step places this one
	}
	same := false
	if dest := lay.NestboxExe(st.cfg.Version); link == dest {
		same, _ = sameContent(st.cfg.Self, dest)
	}
	cutOff, err := st.settle(ctx, same)
	if err != nil {
		return false, err
	}
	loaded, err := st.cfg.Platform.Running(ctx)
	if err != nil {
		return false, fmt.Errorf("asking the system service manager about the system service failed: %w", err)
	}
	if !loaded {
		// One that was started another way is stopped for the switch too.
		if loaded, err = st.keeperRuns(); err != nil {
			return false, err
		}
	}
	if cutOff != nil {
		return true, st.goOn(ctx, cutOff, loaded)
	}
	from := st.versionOf(link)
	var v statusView
	answers := false
	if loaded && st.cfg.Warden != nil {
		v, err = st.status(ctx)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		answers = err == nil
	}
	if same {
		if !answers || !otherVersion(v.Host.Version, st.cfg.Version) {
			return false, st.rerun(ctx, loaded, err)
		}
		from = v.Host.Version // it runs, whatever the link names
	}
	st.pending, st.ran, st.switched = "", true, true
	st.report.From = from
	// Without an answer it is not known what was online: the entry is waited
	// for, by which a person sees that nestbox runs.
	st.wereOnline = []string{entryShort}
	if answers {
		st.wereOnline = onlineIn(v)
	}
	inside := st.cfg.insideService()
	j, err := st.begin(ctx, from, !answers && !inside)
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
			return false, st.follow(ctx, j.ID)
		}
	}
	if inside {
		// The restart ends this process too. The keeper that starts takes the
		// switch from the journal.
		st.handedOn(j)
		return true, st.restartApart(ctx)
	}
	if err := st.drive(ctx, j, loaded); err != nil {
		return false, err
	}
	return st.startNew(ctx, j, loaded)
}

// rerun is an install of the version that is in place. asked is why the
// running warden did not say its version, nil when it did.
func (st *state) rerun(ctx context.Context, loaded bool, asked error) error {
	if loaded && asked != nil {
		st.cfg.Log.WarnErr("install.running", asked, "the running nestbox version could not be read")
		st.unread = asked
	}
	if st.pending == "" {
		return nil
	}
	st.ran, st.switched, st.wereOnline = true, true, []string{entryShort}
	if !loaded {
		return nil // the step of the system service starts the keeper, which goes on
	}
	id := st.pending
	st.pending = ""
	if err := st.cfg.Platform.Restart(ctx); err != nil {
		return err
	}
	return st.follow(ctx, id)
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

// refusal is a switch that is refused before anything changed.
func (st *state) refusal(stage, code string, err error) error {
	return &SwitchError{From: st.report.From, To: st.cfg.Version, Stage: stage, Code: code, Reason: err.Error(), Runs: st.runs(), err: err}
}

// runs says whether the system service runs, for the sentence of a failure.
func (st *state) runs() bool {
	on, err := st.cfg.Platform.Running(context.Background())
	return err == nil && on
}

// begin checks the host, places the program and writes the journal of the
// switch with the first stage that changes something, with this process as its
// driver when own says so.
func (st *state) begin(ctx context.Context, from string, own bool) (*switchlog.Journal, error) {
	st.say(switchlog.StageCheck, st.cfg.Version)
	kind, err := st.checkHost(ctx)
	if err != nil {
		return nil, err
	}
	// A running warden's sweep deletes the versions that nothing names, and
	// works under this lock: it never comes between the program and the
	// journal that names it.
	release, err := st.lockVersions(ctx)
	if err != nil {
		return nil, st.refusal(switchlog.StageFetch, "", err)
	}
	defer release()
	st.say(switchlog.StageFetch, st.cfg.Version)
	if err := errors.Join(st.keepBefore(from), st.place()); err != nil {
		st.putBefore(from)
		code := ""
		if errors.Is(err, syscall.ENOSPC) {
			code = switchlog.CodeNoSpace
		}
		return nil, st.refusal(switchlog.StageFetch, code, err)
	}
	now := st.cfg.Clock.Now()
	j := &switchlog.Journal{ID: switchlog.NewID(now, st.cfg.Version), Caller: switchlog.CallerInstall, Kind: kind, From: from,
		To: st.cfg.Version, OnFailure: switchlog.OnFailureReport, Extensions: st.report.Extensions, AskedBy: st.asker(ctx)}
	stage := switchlog.StageKeeper
	if kind == switchlog.KindConversion {
		stage = switchlog.StageBackup
		old := from
		if old == "" {
			old = "unknown"
		}
		j.Set = switchlog.NewSet(now, old)
	}
	j.Begin(stage, now)
	if own {
		self := switchlog.Self(st.procs())
		j.Driver = &self
	}
	if err := st.record(j); err != nil {
		st.putBefore(from)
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

// checkHost finds which kind of switch this version needs on this host, and
// refuses one that cannot be made.
func (st *state) checkHost(ctx context.Context) (kind string, err error) {
	var forms DataForms
	if st.cfg.Forms != nil {
		if forms, err = st.cfg.Forms(ctx); err != nil {
			return "", st.refusal(switchlog.StageCheck, "", fmt.Errorf("the forms of the stored data cannot be read: %w", err))
		}
	}
	kind = switchlog.KindRolling
	switch forms.State {
	case DataTooNew:
		who := "a later nestbox"
		if forms.By != "" {
			who = "nestbox " + forms.By
		}
		return "", st.refusal(switchlog.StageCheck, codeDataTooNew, fmt.Errorf("the stored data was written by %s in a later form than nestbox %s reads%s",
			who, st.cfg.Version, formsWords(forms.Forms)))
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
		if err := st.checkSpace(ctx); err != nil {
			return "", err
		}
	}
	if st.cfg.CheckExtensions != nil {
		if st.report.Extensions, err = st.cfg.CheckExtensions(ctx); err != nil {
			return "", st.refusal(switchlog.StageCheck, "", fmt.Errorf("the installed extensions cannot be checked: %w", err))
		}
		for _, e := range st.report.Extensions {
			fmt.Fprintf(st.warn, "%s %s rests until it is updated: %s.\n", e.Name, e.Version, strings.Join(e.Problems, "; "))
		}
	}
	return kind, nil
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
// once, which the copy keeps on the disk beside a later one.
func (st *state) checkSpace(ctx context.Context) error {
	if st.cfg.SetSize == nil {
		return nil
	}
	size, err := st.cfg.SetSize(ctx)
	if err != nil {
		return st.refusal(switchlog.StageCheck, "", fmt.Errorf("the size of the stored data cannot be read: %w", err))
	}
	free, err := st.freeSpace()
	if err != nil {
		return st.refusal(switchlog.StageCheck, "", fmt.Errorf("the free space of the disk cannot be read: %w", err))
	}
	if need := 2*size + st.claudeSize(); free < need {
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
// journal as its result. While the warden runs a job that may not be cut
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
	for {
		resp, err := st.cfg.Warden.Call(ctx, req)
		switch {
		case ctx.Err() != nil:
			return false, ctx.Err()
		case err != nil:
			// The keeper ends the warden as the first thing it does, which may
			// cut its answer off.
			st.cfg.Log.WarnErr("switch.begin", logx.Code(err, "no_answer"), "the warden did not answer the request to begin the switch")
			return st.taken(ctx, j)
		case resp.OK && resp.WaitingFor != "":
			if err := st.waitFor(ctx, j, stage, resp.WaitingFor, &waits); err != nil {
				return false, err
			}
			continue
		case resp.OK:
			return true, nil
		}
		refused := resp.Error
		if refused == nil {
			refused = &api.Error{Message: "the warden refused the switch without a reason"}
		}
		if refused.Code == api.CodeUnknownOp {
			return false, nil
		}
		if refused.Code == api.CodeStarting && st.cfg.Clock.Now().Sub(began) < callTimeout {
			if err := clock.Sleep(ctx, st.cfg.Clock, entryPollInterval); err != nil {
				return false, err
			}
			continue
		}
		j.End(switchlog.OutcomeFailed, refused.Code, refused.Message, st.cfg.Clock.Now())
		if err := st.record(j); err != nil {
			st.cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the refusal could not be written into the journal")
		}
		st.putBefore(j.From)
		return false, st.refusal(j.Stage, refused.Code, refused)
	}
}

// waitFor puts the switch j, which was to begin with stage, back into its
// check for a moment, since job runs and may not be cut short, and says so
// once. While it stands there nothing takes it up, whatever starts or ends.
func (st *state) waitFor(ctx context.Context, j *switchlog.Journal, stage, job string, said *string) error {
	self := switchlog.Self(st.procs())
	delete(j.Since, stage)
	j.Begin(switchlog.StageCheck, st.cfg.Clock.Now())
	j.Driver, j.WaitingFor = &self, &switchlog.Waiting{What: job}
	if err := st.record(j); err != nil {
		return st.unrecorded(j, err)
	}
	if w := waitWords(j); w != *said {
		*said = w
		fmt.Fprintln(st.warn, w)
	}
	if err := clock.Sleep(ctx, st.cfg.Clock, entryPollInterval); err != nil {
		j.End(switchlog.OutcomeFailed, switchlog.CodeCancelled, "", st.cfg.Clock.Now())
		if rerr := st.record(j); rerr != nil {
			st.cfg.Log.WarnErr("switch.journal", logx.Code(rerr, switchlog.CodeNotRecorded), "the end of the switch could not be written into the journal")
		}
		st.putBefore(j.From)
		return err
	}
	j.Begin(stage, st.cfg.Clock.Now())
	j.Driver = nil
	if err := st.record(j); err != nil {
		return st.unrecorded(j, err)
	}
	return nil
}

// unrecorded is a switch whose next step could not be written down: it is not
// begun.
func (st *state) unrecorded(j *switchlog.Journal, err error) error {
	st.putBefore(j.From)
	return st.refusal(j.Stage, switchlog.CodeNotRecorded, fmt.Errorf("the journal of the switch could not be written: %w", err))
}

// taken waits a moment for a keeper to take the switch j, which nobody drives.
func (st *state) taken(ctx context.Context, j *switchlog.Journal) (bool, error) {
	now, err := st.untilTaken(ctx, j)
	return err == nil && (now == nil || now.ID != j.ID || now.Driver != nil || now.Result != nil || now.Stage != j.Stage), err
}

// untilTaken reads the journal again until it is not as j holds it, at most
// takenWait, and returns it as read last.
func (st *state) untilTaken(ctx context.Context, j *switchlog.Journal) (*switchlog.Journal, error) {
	began := st.cfg.Clock.Now()
	for {
		now, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
		if err != nil {
			return nil, err
		}
		if now == nil || now.ID != j.ID || now.Result != nil || now.Stage != j.Stage || !sameDriver(now.Driver, j.Driver) {
			return now, nil
		}
		if st.cfg.Clock.Now().Sub(began) >= takenWait {
			return now, nil
		}
		if err := clock.Sleep(ctx, st.cfg.Clock, followPoll); err != nil {
			return nil, err
		}
	}
}

func sameDriver(a, b *switchlog.Driver) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.PID == b.PID && a.Run == b.Run
}

// drive goes through the stages of the switch j up to the links that name its
// version, and then takes this process out of the journal as the driver. A
// failure before that puts everything back.
func (st *state) drive(ctx context.Context, j *switchlog.Journal, loaded bool) error {
	st.byItself = true
	st.say(j.Stage, j.To)
	if j.Driver == nil {
		self := switchlog.Self(st.procs())
		j.Driver = &self
		if err := st.record(j); err != nil {
			return st.goBack(ctx, j, false, switchlog.CodeNotRecorded, fmt.Errorf("the journal of the switch could not be written: %w", err))
		}
	}
	release, err := st.lockVersions(ctx)
	if err != nil {
		return st.goBack(ctx, j, false, "", err)
	}
	// A warden of a version that does not read the journal may have swept the
	// program away.
	if !fileExists(st.cfg.Layout.NestboxExe(j.To)) && j.To == st.cfg.Version {
		err = st.place()
	}
	if err == nil {
		err = st.stopService(ctx, loaded)
	}
	release()
	if err != nil {
		return st.goBack(ctx, j, loaded, "", fmt.Errorf("stopping nestbox: %w", err))
	}
	if j.Stage == switchlog.StageBackup {
		if err := st.runChild(ctx, j, saveData); err != nil {
			return st.goBack(ctx, j, loaded, childCode(err), err)
		}
		if err := st.nextStage(ctx, j, switchlog.StageConvert); err != nil {
			return st.goBack(ctx, j, loaded, switchlog.CodeNotRecorded, err)
		}
		if err := st.runChild(ctx, j, convertData); err != nil {
			return st.goBack(ctx, j, loaded, childCode(err), err)
		}
		if err := st.nextStage(ctx, j, switchlog.StageKeeper); err != nil {
			return st.goBack(ctx, j, loaded, switchlog.CodeNotRecorded, err)
		}
	}
	if err := st.moveLinks(j.To); err != nil {
		return st.goBack(ctx, j, loaded, "", err)
	}
	// The version is in place: from here on nothing is put back.
	st.dropBefore(j.To)
	j.Driver = nil
	if err := st.record(j); err != nil {
		// A keeper waits for a driver that still runs, so this process ends.
		return st.inPlace(j, switchlog.CodeNotRecorded, errors.Join(err, st.start(ctx, loaded)))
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

func (st *state) runChild(ctx context.Context, j *switchlog.Journal, what string) error {
	lay := st.cfg.Layout
	log := st.cfg.Log.WithCID(j.ID)
	err := switchChild{exe: lay.NestboxExe(j.To), what: what, journal: lay.SwitchJournal(), dir: lay.Data, env: st.cfg.Environ,
		clk: st.cfg.Clock, said: func(line string) {
			log.Info("switch.child", "the new version's program said a line", "command", what, "line", line)
		}}.run(ctx)
	if err != nil {
		log.Error("switch.child", logx.Code(err, childCode(err)), "a step of the switch failed", "command", what)
	}
	return err
}

// stopService stops the system service where it is loaded and waits until
// nothing of this install runs.
func (st *state) stopService(ctx context.Context, loaded bool) error {
	ps := st.keeperProcs()
	if loaded {
		if err := st.cfg.Platform.Stop(ctx); err != nil {
			return err
		}
	}
	return st.waitStopped(ctx, ps)
}

func (st *state) start(ctx context.Context, loaded bool) error {
	if !loaded {
		return nil
	}
	return st.cfg.Platform.Start(context.WithoutCancel(ctx))
}

// goBack ends a switch that failed before the new version was in place: the
// copy of the stored data is put back, then the result written, and only then
// does the version before start again.
func (st *state) goBack(ctx context.Context, j *switchlog.Journal, stopped bool, code string, cause error) error {
	if ctx.Err() != nil {
		code, cause = switchlog.CodeCutOff, errors.New("install was interrupted")
	}
	if code == "" {
		code = switchlog.CodeCutOff
	}
	e := &SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: code, Reason: cause.Error(), Runs: stopped,
		Log: st.cfg.Layout.InstallLog(), err: cause}
	st.cfg.Log.Error("switch.failed", logx.Code(cause, code), "the switch failed; the version before stays", "stage", j.Stage)
	rest := context.WithoutCancel(ctx)
	if err := st.putBack(rest, j); err != nil {
		// Without a result the journal keeps every keeper that reads it from
		// starting a warden on data put back in part; it tries again itself.
		st.cfg.Log.Error("switch.back", logx.Code(err, "put_back_failed"), "the stored data could not be put back whole")
		e.Half, e.Reason = true, strings.TrimRight(e.Reason, ". \n")+"; "+err.Error()
		if stopped && releases.ValidVersion(j.From) && releases.Compare(j.From, journalSince) >= 0 {
			e.Reason = joinReason(e.Reason, st.cfg.Platform.Start(rest))
		}
		return e
	}
	j.End(switchlog.OutcomeReturned, code, cause.Error(), st.cfg.Clock.Now())
	if err := st.record(j); err != nil {
		st.cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the end of the switch could not be written")
	}
	st.putBefore(j.From)
	if !stopped {
		e.Runs = st.runs()
	} else if err := st.cfg.Platform.Start(rest); err != nil {
		e.Runs, e.Reason = false, joinReason(e.Reason, fmt.Errorf("the system service could not be started again: %w", err))
	}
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
	release, err := switchlog.Lock(ctx, st.cfg.Clock, st.cfg.Layout)
	if err != nil {
		return err
	}
	defer release()
	return switchlog.PutBack(st.cfg.Layout, j.Set)
}

// inPlace is a failure after which the new version stays in place.
func (st *state) inPlace(j *switchlog.Journal, code string, err error) error {
	return &SwitchError{From: j.From, To: j.To, Stage: j.Stage, Code: code, Reason: err.Error(), InPlace: true, Log: st.switchLog(), err: err}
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
func (st *state) startNew(ctx context.Context, j *switchlog.Journal, loaded bool) (ended bool, err error) {
	switch {
	case !loaded && st.cfg.Platform.Supervised():
		st.result(j, "nestbox %s is placed; the switch goes on when nestbox starts.", j.To)
		return true, nil
	case !loaded && !st.registered():
		st.pending = j.ID
		return false, nil
	}
	if err := st.cfg.Platform.Start(ctx); err != nil {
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

// handedOn is the result of an install in a session: the service it runs in
// restarts with the switch.
func (st *state) handedOn(j *switchlog.Journal) {
	st.result(j, "nestbox %s is in place. The services restart now; the result follows in this session.", j.To)
}

// result prints the last line of an install that ends when it hands the switch
// on.
func (st *state) result(j *switchlog.Journal, format string, a ...any) {
	st.report.Outcome, st.report.Stage = OutcomeInstalled, j.Stage
	st.report.Message = fmt.Sprintf(format, a...)
	fmt.Fprintln(st.out, st.report.Message)
}

// follow reads the journal until the switch id has ended and says each stage as
// it begins and what it waits for.
func (st *state) follow(ctx context.Context, id string) error {
	seen, since := "", st.cfg.Clock.Now()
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
			if w := waitWords(j); w != waits {
				if waits = w; w != "" {
					fmt.Fprintln(st.warn, w)
				}
			}
			at := j.Stage
			if j.Trial != nil {
				at += fmt.Sprint(j.Trial.Attempts)
			}
			if at != seen || j.WaitingFor != nil {
				seen, since = at, now
			}
			if limit := stageLimit(j); now.Sub(since) > limit {
				err := fmt.Errorf("it has not ended after %d minutes", int(limit/time.Minute))
				if st.names(j) {
					return st.inPlace(j, switchlog.CodeStartFailed, err)
				}
				return &SwitchError{From: j.From, To: j.To, Stage: j.Stage, Reason: err.Error(), Log: st.switchLog(), Runs: st.runs(), err: err}
			}
		}
		if err := clock.Sleep(ctx, st.cfg.Clock, followPoll); err != nil {
			return err
		}
	}
}

// stageLimit is how long the stage of j may take before install says that it
// does not end.
func stageLimit(j *switchlog.Journal) time.Duration {
	switch j.Stage {
	case switchlog.StageBackup:
		return switchlog.ConvertLimit + stageSlack
	case switchlog.StageConvert:
		return time.Duration(1+len(j.ByWay))*switchlog.ConvertLimit + stageSlack
	}
	return startLimit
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
		st.dropBefore(j.To)
		return nil
	}
	reason := r.Detail
	if reason == "" {
		reason = r.Code
	}
	e := &SwitchError{From: j.From, To: j.To, Stage: r.Stage, Code: r.Code, Reason: reason, Log: st.switchLog()}
	if r.Outcome == switchlog.OutcomeFailed && st.names(j) {
		e.InPlace = true
		st.dropBefore(j.To)
		return e
	}
	e.Runs = st.runs()
	st.putBefore(j.From)
	return e
}

// stageBegins is the line that says a stage begins; a stage without one is
// followed at once by the result.
var stageBegins = map[string]string{
	switchlog.StageFetch:    "Placing nestbox %s...",
	switchlog.StageCheck:    "Checking this host for nestbox %s...",
	switchlog.StageWarden:   "Starting the warden of nestbox %s...",
	switchlog.StageServices: "Restarting the services on nestbox %s...",
	switchlog.StageBackup:   "Copying the stored data before nestbox %s converts it...",
	switchlog.StageConvert:  "Converting the stored data for nestbox %s...",
	switchlog.StageKeeper:   "Changing to nestbox %s; all services restart...",
	switchlog.StageStart:    "Starting nestbox %s...",
}

// say prints that a stage begins, once for each.
func (st *state) say(stage, to string) {
	if st.said == nil {
		st.said = map[string]bool{}
	}
	if text := stageBegins[stage]; text != "" && !st.said[stage] {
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

// waitWords is the line that says what a switch waits for, "" for nothing.
func waitWords(j *switchlog.Journal) string {
	w := j.WaitingFor
	if w == nil || j.Result != nil {
		return ""
	}
	switch w.What {
	case "idle":
		return "Waiting for idle folders: " + strings.Join(w.Folders, ", ") + "."
	}
	return "Waiting for " + api.JobEnd(w.What) + "."
}
