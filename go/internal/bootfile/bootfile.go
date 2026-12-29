// Package bootfile is the feature module that keeps the start-at-boot files
// install wrote: at warden start and then every checkInterval it compares
// each file with the digest install recorded, puts a missing or changed one
// back where nestbox may, and says what it did in the event
// boot_file_changed. It also gives the status the state of the nestbox
// command's link and of the last check.
//
// Install records what the check needs as rows of the setup_steps table: the
// digest of each file and the whole system service Spec the definitions were made
// from. The module reads those rows, and records the digest of a definition it
// writes anew after an update; it does not import the installer.
package bootfile

import (
	"context"
	"os"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// Name is the module's name.
const Name = "bootfile"

// checkInterval is how often the files are compared after the check at
// warden start.
//
//nestbox:fixed boot_file_check_interval
const checkInterval = time.Hour

// checkTimeout bounds one check: reading a few files and, when one is put
// back, asking the system service manager to load it.
const checkTimeout = 2 * time.Minute

var codeBootFileChanged = events.Define("boot_file_changed", events.Action, events.Brief("boot file changed"),
	events.Says(outcomePutBack, "The start-at-boot file {path:path} was {how}; nestbox put it back.", ""),
	events.Says(outcomeLeft, "The start-at-boot file {path:path} is {how}; system_service.restore is off.",
		"Turn system_service.restore on to have nestbox put it back, or run 'nestbox install' to put it back now."),
	events.Says(formNotPutBack, "The start-at-boot file {path:path} is {how} and could not be put back.", "Run 'nestbox install' to put it back."),
	events.Says(formNotPutBackBoot, "The start-at-boot file {path:path} is {how} and could not be put back.",
		"Run 'nestbox autostart on' to put it back."),
	events.Says(outcomeOtherInstall, "{name} belongs to another nestbox install ({other:path}); nothing was put back.", ""),
	events.Doc("A start-at-boot file is missing or differs from what install wrote; the event says whether it was put back (it closes at once), left (system_service.restore is off) or could not be put back (the error is in its error field). While it is left or not put back, the host may not start its services after a reboot. When the system service of this install's name is loaded from another install's definition file, nothing is checked or put back and the event says so. It closes when the file is right again, after nestbox autostart on (the macOS boot system service), nestbox install or with system_service.restore on."))

var keyRestore = settings.Bool("system_service.restore", true, decl.Host,
	settings.Confirm(decl.AtOnce), settings.Effect(decl.Now),
	settings.Doc("Put back a missing or changed start-at-boot file; off: only record an event."),
	settings.Details("The file is what starts nestbox with the host. The event `boot_file_changed` says what was found, "+
		"whether the file is put back or not.\n\n"+
		"After an update nestbox also writes the file of the new version where it differs; off: the earlier one stays "+
		"until the next `nestbox install`."),
	settings.Example("false", "Only be told when the file changes."))

// Checker is what the module needs of the system service manager; *service.Manager
// is the real one.
type Checker interface {
	Check(spec sysservice.Spec, rec sysservice.Recorded) ([]sysservice.Finding, error)
	Restore(ctx context.Context, f sysservice.Finding) error
	// Definition is the system service's name and definition file.
	Definition() (name, file string)
	// OtherInstall is the other install whose definition the loaded system
	// service of this name came from, nil when there is none.
	OtherInstall(ctx context.Context) (*sysservice.OtherInstall, error)
	// HasBootService reports a separate boot system service (macOS): without
	// it installed, nothing starts nestbox after a reboot until nestbox
	// autostart on or nestbox install is run.
	HasBootService() bool
	// BootTodo is the command that makes the system service start with the
	// host where it has no separate boot system service, "" when it does.
	BootTodo() string
	// Enabled asks whether the system service manager starts nestbox by the definition
	// that it has.
	Enabled(ctx context.Context) (bool, error)
	// StartsAtBoot is what starts nestbox with the host, own where that is
	// nestbox's own system service, by the files the check is of.
	StartsAtBoot() (by string, own bool)
	// Withdraw removes those files where it is not.
	Withdraw(ctx context.Context, spec sysservice.Spec, rec sysservice.Recorded) (removed, left []string, err error)
}

var _ Checker = (*sysservice.Manager)(nil)

// Option tunes a Module.
type Option func(*Module)

// WithChecker makes the module use c instead of the host's system service
// manager (tests).
func WithChecker(c Checker) Option { return func(m *Module) { m.chk = c } }

// WithRoot makes the check of an Unraid installation look for the plugin's
// files under root instead of / (tests).
func WithRoot(root string) Option { return func(m *Module) { m.root = root } }

// Module is the start-at-boot check.
type Module struct {
	chk     Checker
	root    string
	c       core.Core
	running bool
	last    lastCheck
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{}
	for _, o := range opts {
		o(m)
	}
	return m
}

func (*Module) Name() string { return Name }

func (*Module) Declare(d *decl.Decl) {
	d.Key(keyRestore)
	d.Code(codeBootFileChanged)
	d.Limit(decl.Limit{Name: "boot_encrypted_mac_needs_unlock", Environments: []string{"macos"},
		Text: "On a Mac with an encrypted disk and no automatic login, someone must unlock it after a reboot before " +
			"nestbox can run."},
		decl.Limit{Name: "boot_mac_needs_autostart", Environments: []string{"macos"},
			Text: "On macOS nestbox starts at boot only after nestbox autostart on has installed its start-at-boot " +
				"system service; without it, nestbox runs again after a reboot only once nestbox install or " +
				"nestbox autostart on is run."})
}

// Outcomes of one file in a check, as the event and the status say them.
const (
	outcomePutBack      = "put_back"
	outcomeLeft         = "left"
	outcomeNeedsInstall = "needs_install"
	outcomeOtherInstall = "other_install"
	outcomeOK           = "ok"
)

// lastCheck is what the status says of the latest check.
type lastCheck struct {
	at    time.Time
	state string // "", or the worst outcome of the files
	files int
	when  string // "boot": starts at boot; "none": nothing starts it after a reboot; "" unknown
	todo  string // for "none": the command that changes it
	by    string // who starts it at boot, where that is not nestbox's own system service
}

// fileResult is what one check found and did for one file.
type fileResult struct {
	Boot    bool // the file needs administrator rights: nestbox autostart on puts it back
	Path    string
	State   sysservice.State
	Outcome string
	Err     string
	// Digest is that of a definition written anew for this version, to be
	// recorded.
	Digest string
	// Name and Other are the system service's name and the other install's
	// definition file, for the outcome other_install.
	Name, Other string
}

func (m *Module) Start(c core.Core) error {
	m.c = c
	if m.chk == nil {
		env, err := sysservice.Environment()
		if err == nil {
			var mgr *sysservice.Manager
			if mgr, err = sysservice.New(sysservice.Config{Layout: c.Layout(), Env: env, Plugin: sysservice.PluginName(os.Getenv), Root: m.root}); err == nil {
				m.chk = mgr
			}
		}
		if err != nil {
			c.Log().Warn("bootfile.start", "no_service_manager", "the start-at-boot files are not checked on this system", "error", err.Error())
		}
	}
	c.Contribute(core.StatusPart(m.statusPart))
	c.Contribute(core.BootReader(m.starts))
	m.tick()
	return nil
}

// tick is the check at warden start and every checkInterval after it.
func (m *Module) tick() {
	m.c.At(m.c.Now().Add(checkInterval), core.Observe, "boot_file_check", m.tick)
	if m.chk == nil || m.running {
		return
	}
	spec, rec, ok := m.recorded()
	if by, own := m.chk.StartsAtBoot(); !own {
		m.withdraw(by, spec, rec, ok)
		return
	}
	if !ok {
		return
	}
	restore := keyRestore.Get(m.c.Settings())
	m.running = true
	core.Go(m.c, "boot_file_check", checkTimeout, struct{}{}, func(ctx context.Context, _ struct{}) ([]fileResult, error) {
		return m.check(ctx, spec, rec, restore)
	}, m.checked)
}

// withdraw gives up the start-at-boot files where another starts nestbox with the
// host: nestbox's own are removed and checked no longer. What install recorded of them
// stays, by which they are put back once they are nestbox's again; without a record
// (known is false) there is nothing to remove. A file that is left would start nestbox
// too: the status says so, and the log once.
func (m *Module) withdraw(by string, spec sysservice.Spec, rec sysservice.Recorded, known bool) {
	m.running = true
	type files struct{ removed, left []string }
	core.Go(m.c, "boot_file_check", checkTimeout, struct{}{}, func(ctx context.Context, _ struct{}) (files, error) {
		if !known {
			return files{}, nil
		}
		removed, left, err := m.chk.Withdraw(ctx, spec, rec)
		return files{removed, left}, err
	}, func(f files, err error) {
		m.running = false
		for _, path := range f.removed {
			m.c.Log().Info("bootfile.withdraw", "a start-at-boot file of nestbox's was removed, since another starts it with the host", "file", path, "by", by)
		}
		if err != nil {
			m.c.Log().WarnErr("bootfile.withdraw", logx.Code(err, "remove_failed"), "the start-at-boot files could not be removed")
			return
		}
		state := outcomeOK
		for _, path := range f.left {
			state = outcomeLeft
			if m.last.by != by || m.last.state != outcomeLeft {
				m.c.Log().Warn("bootfile.withdraw", "file_left", "a start-at-boot file was left though another starts nestbox with the host: it was changed, or needs administrator rights",
					"file", path, "by", by)
			}
		}
		for path := range rec {
			m.c.Resolve(codeBootFileChanged, "", path)
		}
		m.last = lastCheck{at: m.c.Now(), state: state, when: "boot", by: by}
	})
}

// recorded reads what install recorded: the Spec and the digests. ok is false
// when install recorded no Spec or no file, so there is nothing to check.
func (m *Module) recorded() (spec sysservice.Spec, rec sysservice.Recorded, ok bool) {
	rec = sysservice.Recorded{}
	var specText string
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT name, value FROM setup_steps WHERE name = ? OR substr(name, 1, ?) = ?`,
			sysservice.SpecRow, len(sysservice.BootFilePrefix), sysservice.BootFilePrefix)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name, value string
			if err := rows.Scan(&name, &value); err != nil {
				return err
			}
			if name == sysservice.SpecRow {
				specText = value
			} else if path, is := sysservice.BootFilePath(name); is {
				rec[path] = value
			}
		}
		return rows.Err()
	})
	if err != nil {
		m.c.Log().WarnErr("bootfile.read", logx.Code(err, "db_read"), "the start-at-boot records could not be read")
		return spec, nil, false
	}
	if specText == "" || len(rec) == 0 {
		return spec, nil, false
	}
	spec, err = sysservice.DecodeSpec(specText)
	if err != nil {
		m.c.Log().WarnErr("bootfile.read", logx.Code(err, "spec_unreadable"), "the recorded system service definition could not be read")
		return spec, nil, false
	}
	return spec, rec, true
}

// check compares the files and puts back what it may; it runs as a worker.
func (m *Module) check(ctx context.Context, spec sysservice.Spec, rec sysservice.Recorded, restore bool) ([]fileResult, error) {
	other, err := m.chk.OtherInstall(ctx)
	if err != nil {
		return nil, err
	}
	if other != nil {
		// Another install's system service holds this install's name: its
		// files are not this install's to put back.
		_, own := m.chk.Definition()
		return []fileResult{{Path: own, Outcome: outcomeOtherInstall, Name: other.Name, Other: other.Definition}}, nil
	}
	findings, err := m.chk.Check(spec, rec)
	if err != nil {
		return nil, err
	}
	var out []fileResult
	for _, f := range findings {
		r := fileResult{Path: f.File.Path, Boot: !f.File.Restorable, State: f.State, Outcome: outcomeOK}
		switch {
		case f.State == sysservice.Match:
		case f.State == sysservice.Outdated:
			// An update brings no install, so the check brings the definition of
			// this version. The one before starts nestbox too: no event.
			if !restore {
				break
			}
			if err := m.chk.Restore(ctx, f); err != nil {
				r.Err = err.Error()
			} else {
				r.Digest = sysservice.Hash(f.File.Content)
			}
		case !f.File.Restorable:
			r.Outcome = outcomeNeedsInstall
		case !restore:
			r.Outcome = outcomeLeft
		default:
			if err := m.chk.Restore(ctx, f); err != nil {
				r.Outcome, r.Err = outcomeNeedsInstall, err.Error()
			} else {
				r.Outcome = outcomePutBack
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// checked records the outcome in the loop: the events and the status state.
func (m *Module) checked(results []fileResult, err error) {
	m.running = false
	if err != nil {
		m.c.Log().WarnErr("bootfile.check", logx.Code(err, "check_failed"), "the start-at-boot files could not be checked")
		return
	}
	worst := outcomeOK
	rank := map[string]int{outcomeOK: 0, outcomePutBack: 1, outcomeLeft: 2, outcomeNeedsInstall: 3, outcomeOtherInstall: 4}
	txErr := m.c.Tx(func(tx *store.Tx) error {
		for _, r := range results {
			if rank[r.Outcome] > rank[worst] {
				worst = r.Outcome
			}
			if r.Digest != "" {
				if _, err := tx.Exec(`UPDATE setup_steps SET value = ? WHERE name = ?`, r.Digest, sysservice.BootFileRow(r.Path)); err != nil {
					return err
				}
				m.c.Log().Info("bootfile.check", "the system service's definition was written anew for this version", "file", r.Path)
			} else if r.State == sysservice.Outdated {
				m.c.Log().Warn("bootfile.check", "definition_outdated", "the system service's definition is that of an earlier version "+
					"(system_service.restore is off, or it could not be written)", "file", r.Path, "error", r.Err)
			}
			if r.Outcome == outcomeOK {
				m.c.Resolve(codeBootFileChanged, "", r.Path)
				continue
			}
			m.c.Emit(codeBootFileChanged, occurrence(r))
			if r.Outcome == outcomePutBack {
				// Put back: the matter is told and closed at once.
				m.c.Resolve(codeBootFileChanged, "", r.Path)
			}
		}
		return nil
	})
	if txErr != nil {
		m.c.Log().WarnErr("bootfile.check", logx.Code(txErr, "db_write"), "the start-at-boot events could not be recorded")
	}
	m.last = lastCheck{at: m.c.Now(), state: worst, files: len(results)}
	m.last.when, m.last.todo = m.startsAt(results)
}

// startsAt says whether the system service starts at boot, from a check's
// results, and the command to run when it does not: at boot where it comes with
// the system service, on Linux once the account lingers; where a separate
// boot system service exists (macOS), at boot only while its file, recorded
// by nestbox autostart on, is in place as written. Without it, "none": nothing
// starts nestbox after a reboot until nestbox autostart on or nestbox install
// is run.
func (m *Module) startsAt(results []fileResult) (when, todo string) {
	if !m.chk.HasBootService() {
		if todo := m.chk.BootTodo(); todo != "" {
			return "none", todo
		}
		return "boot", ""
	}
	for _, r := range results {
		if r.Outcome == outcomeOtherInstall {
			return "", ""
		}
		if r.Boot && (r.State == sysservice.Match || r.State == sysservice.Outdated) { // the one before starts nestbox too
			return "boot", ""
		}
	}
	return "none", "nestbox autostart on"
}

// lookTimeout bounds the look at the system service that a query waits for.
const lookTimeout = 5 * time.Second

// starts looks now whether nestbox starts with the host, putting nothing back: "on",
// "off", or "unknown" where that cannot be told, as beside another install's system
// service.
func (m *Module) starts(answer func(string)) {
	if m.chk == nil {
		answer("unknown")
		return
	}
	if _, own := m.chk.StartsAtBoot(); !own {
		answer("on")
		return
	}
	spec, rec, ok := m.recorded()
	if !ok {
		answer("unknown")
		return
	}
	core.Go(m.c, "boot_file_look", lookTimeout, struct{}{}, func(ctx context.Context, _ struct{}) (string, error) {
		other, err := m.chk.OtherInstall(ctx)
		if err != nil || other != nil {
			return "", err
		}
		findings, err := m.chk.Check(spec, rec)
		if err != nil {
			return "", err
		}
		if on, err := m.chk.Enabled(ctx); err != nil {
			return "", err
		} else if !on {
			return "none", nil
		}
		var results []fileResult
		for _, f := range findings {
			if f.File.Restorable && f.State == sysservice.Missing && !m.chk.HasBootService() {
				return "none", nil // on macOS the other file alone counts
			}
			results = append(results, fileResult{Boot: !f.File.Restorable, State: f.State})
		}
		when, _ := m.startsAt(results)
		return when, nil
	}, func(when string, err error) {
		answer(map[bool]string{true: "unknown", false: map[string]string{"boot": "on", "none": "off"}[when]}[err != nil || when == ""])
	})
}

// Wordings of a file that could not be put back: install puts back the
// system service's own files, autostart on the macOS boot system service.
const (
	formNotPutBack     = "not_put_back"
	formNotPutBackBoot = "not_put_back_boot"
)

func occurrence(r fileResult) events.Occurrence {
	if r.Outcome == outcomeOtherInstall {
		return events.Occurrence{Key: r.Path, Form: outcomeOtherInstall,
			Fields: map[string]string{"path": r.Path, "outcome": r.Outcome, "name": r.Name, "other": r.Other}}
	}
	how := "missing"
	if r.State == sysservice.Changed {
		how = "different from what install wrote"
	}
	o := events.Occurrence{Key: r.Path, Form: r.Outcome,
		Fields: map[string]string{"path": r.Path, "state": r.State.String(), "outcome": r.Outcome, "how": how}}
	switch r.Outcome {
	case outcomePutBack, outcomeLeft:
	default:
		if r.Err != "" {
			o.Fields["error"] = r.Err
		}
		o.Form = formNotPutBack
		if r.Boot {
			o.Form = formNotPutBackBoot
		}
	}
	return o
}

// statusPart gives the host fields the module owns.
func (m *Module) statusPart(b *statusdoc.Builder) {
	lay := m.c.Layout()
	b.Host("install.link", map[string]any{"path": lay.Shortcut(), "state": fsx.ShortcutState(lay.Shortcut(), lay.Bin())},
		"the nestbox command's link")
	state := "not_checked"
	var at, when any
	if !m.last.at.IsZero() {
		state, at = m.last.state, m.last.at.UTC()
		if m.last.when != "" {
			when = m.last.when
		}
	}
	// when: "boot", it starts at boot; "none", nothing starts it after a
	// reboot until the command in todo is run; null unknown.
	var by any // null where nestbox's own system service does
	if m.last.by != "" {
		by = m.last.by
	}
	b.Host("install.start_at_boot", map[string]any{"state": state, "checked_at": at, "when": when, "todo": m.last.todo, "by": by},
		"the start-at-boot check")
	var service any // none where another starts nestbox
	if m.chk != nil && m.last.by == "" {
		name, file := m.chk.Definition()
		service = map[string]any{"name": name, "definition": file}
	}
	b.Host("install.system_service", service, "the system service manager")
}
