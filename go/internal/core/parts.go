package core

import (
	"context"
	"nestbox/internal/settings"
	"slices"
	"strings"

	"nestbox/internal/core/change"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// Part is one of a module's contributors, made by StatusPart, TextPart,
// SpecPart, ImpactPart, SettingPart or BeforeHello and added with
// Core.Contribute.
type Part struct{ add func(h *handle) }

// Contribute adds a contributor of the module.
func (h *handle) Contribute(p Part) {
	if p.add != nil {
		p.add(h)
	}
}

// StatusPart contributes the module's fields of the host and of each
// folder to the status; Core.Status makes the document from every
// contributor.
func StatusPart(fn statusdoc.Contributor) Part {
	return Part{func(h *handle) { h.w.statusParts = append(h.w.statusParts, statusdoc.Part{Module: h.module, Fn: fn}) }}
}

// TextPart contributes to the session-start and turn-start text the hook
// program brings to a session; Core.Text asks every contributor, in the
// order they were added, and joins what they say with a line break.
func TextPart(fn hooktext.Contributor) Part {
	return Part{func(h *handle) { h.w.textParts = append(h.w.textParts, fn) }}
}

// SpecPart contributes to the launch spec of every folder's service, the entry's
// too, by the folder's short name.
func SpecPart(fn SpecContributor) Part {
	return SpecPartOf(decl.JudgedOnline, func(of ipc.Service, d *SpecDraft) { fn(of.Name, d) })
}

// SpecPartOf contributes to the launch specs of the services whose kind of answers
// yes to.
func SpecPartOf(of func(decl.ServiceKind) bool, fn func(ipc.Service, *SpecDraft)) Part {
	return Part{func(h *handle) { h.w.specs.Add(of, fn) }}
}

// StartInput contributes an input of the launch specs that is read from the
// host and can be too old for a service's start. Before the warden has a
// service start, it asks fn: false when what was read may be used; true when
// it is read again, and then fn calls done in the loop once that has ended,
// whatever came of it. The start waits for it.
func StartInput(fn func(done func()) bool) Part {
	return Part{func(h *handle) { h.w.startInputs = append(h.w.startInputs, fn) }}
}

// ServicesBeside contributes the services that a module has beside the folders':
// the keeper is to hold each, from the launch spec that is built for it. fn runs
// whenever the desired state is assembled; Services.InvalidateSpecs has it
// assembled again. One that is not to run is held (Services.Hold).
func ServicesBeside(fn func() []ipc.Service) Part {
	return Part{func(h *handle) { h.w.specs.AddServices(fn) }}
}

// ImpactPart contributes what a folder's disabling or removal affects in the
// module's part of the host; Core.Impact asks every contributor.
func ImpactPart(fn ImpactContributor) Part {
	return Part{func(h *handle) { h.w.impactParts = append(h.w.impactParts, fn) }}
}

// SettingPart contributes what the module says of a setting that was changed,
// for a folder's one with the folder: a sentence the answer ends with, "" when
// it has nothing to say. Core.SettingSays asks every contributor once the
// change is in effect.
func SettingPart(fn func(key, folder string) string) Part {
	return Part{func(h *handle) { h.w.settingParts = append(h.w.settingParts, settingPart{h.module, fn}) }}
}

// Unshown is what a module knows of the folders whose sessions show the user nothing of the
// messages that come in until their service starts again: Now gives those, and Says tells of
// the ones among folders that still are, "" where none is.
type Unshown struct {
	Now  func() []string
	Says func(folders []string) string
}

// UnshownPart contributes it, and UnshownOf gives it; there is never such a folder without one.
func UnshownPart(u Unshown) Part { return Part{func(h *handle) { h.w.unshown = u }} }

func UnshownOf(c Core) Unshown {
	if h, ok := c.(*handle); ok && h.w.unshown.Now != nil {
		return h.w.unshown
	}
	return Unshown{Now: func() []string { return nil }, Says: func([]string) string { return "" }}
}

// SettingCheck contributes why a value that somebody sets for a setting, now, cannot be
// taken where it was was, both as TOML text; nil where it can. A value that stands in a
// file is not asked about.
func SettingCheck(fn func(key, folder, was, now string) error) Part {
	return Part{func(h *handle) { h.w.settingChecks = append(h.w.settingChecks, fn) }}
}

// NextSettings contributes what the module says of the settings next, as a change of keys
// would leave them: why they cannot stand together, or, for the question before the change,
// what they do that the values do not show.
func NextSettings(fn func(next *settings.Set, keys []string) (note string, refused error)) Part {
	return Part{func(h *handle) { h.w.nextSettings = append(h.w.nextSettings, fn) }}
}

// SettingsNext asks every module about the settings next.
func SettingsNext(c Core, next *settings.Set, keys ...string) (notes []string, refused error) {
	if h, ok := c.(*handle); ok {
		for _, fn := range h.w.nextSettings {
			note, err := fn(next, keys)
			if err != nil {
				return nil, err
			}
			if note != "" {
				notes = append(notes, note)
			}
		}
	}
	return notes, nil
}

// SettingRefused is the first reason that a module gives against a new value.
func SettingRefused(c Core, key, folder, was, now string) error {
	if h, ok := c.(*handle); ok {
		for _, fn := range h.w.settingChecks {
			if err := fn(key, folder, was, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// ListKeeper contributes what the module does whose settings are lists in which the order
// counts, and ListsOf gives it; its Owns answers no where there is none.
func ListKeeper(l change.Lists) Part {
	return Part{func(h *handle) { h.w.lists, h.w.listsBy = l, h.module }}
}

func ListsOf(c Core) change.Lists {
	if h, ok := c.(*handle); ok && h.w.lists.Owns != nil {
		return h.w.lists
	}
	return change.Lists{Owns: func(string) bool { return false }}
}

// settingPart is a module's SettingPart.
type settingPart struct {
	module string
	fn     func(key, folder string) string
}

// SettingSays joins what the modules say of a changed setting.
func (h *handle) SettingSays(key, folder string) string { return h.settingSays(key, folder, "") }

// OthersSay is SettingSays without the module of ListKeeper, which said its own in
// Lists.Done.
func OthersSay(c Core, key, folder string) string {
	h := c.(*handle)
	return h.settingSays(key, folder, h.w.listsBy)
}

func (h *handle) settingSays(key, folder, but string) string {
	var out []string
	for _, p := range h.w.settingParts {
		if p.module == but {
			continue
		}
		h.w.handle("core.setting_says", key, func() {
			if s := p.fn(key, folder); s != "" {
				out = append(out, s)
			}
		})
	}
	return strings.Join(out, " ")
}

// BeforeHello registers a check that runs before the warden says hello to the
// keeper: the checks run once, in workers, when the warden connects. When
// every one has passed, hello goes out. When one failed, a warden on trial (the
// keeper names a known-good warden of another version) sends no hello, so the
// keeper counts the trial as failed and returns to the known-good warden; any
// other warden logs the failure and says hello, since there is no other warden
// to return to. after, when not nil, gets the check's result in the loop. The
// check must not touch module state, the database or the events store.
func BeforeHello(name string, check func(ctx context.Context) error, after func(error)) Part {
	return Part{func(h *handle) {
		h.w.gates = append(h.w.gates, helloGate{module: h.module, name: name, check: check, after: after})
	}}
}

// JobsUnderWay contributes which of the module's jobs are under way that may not be cut
// short. The module says each beginning and end with JobsChanged.
func JobsUnderWay(fn func() []jobs.Job) Part {
	return Part{func(h *handle) { h.w.jobs.Add(h.module, fn) }}
}

// RestartsAfterJobs has the module's waiting restarts wait for the others' jobs too, but for
// the applies whose callback is named.
func RestartsAfterJobs(but ...string) Part {
	return Part{func(h *handle) { h.w.jobs.AfterOthers(h.module, but...) }}
}

// Jobs are the jobs under way of every module but c's own, by their names.
func Jobs(c Core) []jobs.Job {
	h, ok := c.(*handle)
	if !ok {
		return nil
	}
	return h.w.jobs.Beside(h.module)
}

// JobRuns says whether a job of another module with one of the names is under way.
func JobRuns(c Core, names ...string) bool {
	return slices.ContainsFunc(Jobs(c), func(j jobs.Job) bool { return slices.Contains(names, j.Name) })
}

// JobsChanged tells every module that one of c's jobs began or ended.
func JobsChanged(c Core) {
	if h, ok := c.(*handle); ok {
		c.Notify(jobs.Notify, h.module)
		h.w.holds.CheckAll()
	}
}
