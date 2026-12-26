package core

import (
	"context"
	"strings"

	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/statusdoc"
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

// SpecPart contributes to every service's launch spec.
func SpecPart(fn SpecContributor) Part {
	return Part{func(h *handle) { h.w.specParts = append(h.w.specParts, fn) }}
}

// StartInput contributes an input of the launch specs that is read from the
// host and can be too old for a service's start. Before the warden has a
// service start, it asks fn: false when what was read may be used; true when
// it is read again, and then fn calls done in the loop once that has ended,
// whatever came of it. The start waits for it.
func StartInput(fn func(done func()) bool) Part {
	return Part{func(h *handle) { h.w.startInputs = append(h.w.startInputs, fn) }}
}

// ExtensionServices contributes the extensions' background services to the
// keeper's desired state: their launch specs and the keys of those turned
// off, each keyed by ipc.ExtensionKey. fn runs whenever the desired state is
// assembled; Services.InvalidateSpecs has it assembled again.
func ExtensionServices(fn func() (specs []ipc.LaunchSpec, disabled []string)) Part {
	return Part{func(h *handle) { h.w.extServices = append(h.w.extServices, fn) }}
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
	return Part{func(h *handle) { h.w.settingParts = append(h.w.settingParts, fn) }}
}

// SettingSays joins what the modules say of a changed setting.
func (h *handle) SettingSays(key, folder string) string {
	var out []string
	for _, p := range h.w.settingParts {
		h.w.handle("core.setting_says", key, func() {
			if s := p(key, folder); s != "" {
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
