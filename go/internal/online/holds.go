package online

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
)

// offVar finds a variable that stops Remote Control in the folder's
// service's environment.
func (m *Module) offVar(folder string) (string, bool) {
	v, _, ok := m.offVarSource(folder)
	return v, ok
}

// sourceLoginShell names the login shell's environment as a variable's
// source: the launch specification's environment is built from it.
const sourceLoginShell = "the login shell's environment"

// offVarSource finds a variable that stops Remote Control in the folder's
// service's environment and where it comes from: the env block of a Claude
// Code settings file of the folder's levels (the user's, the folder's, the
// managed ones), highest level first, as those override the process
// environment; else the environment the keeper starts the service with, which
// comes from the login shell.
func (m *Module) offVarSource(folder string) (name, source string, ok bool) {
	sp, has := m.c.Servers().Spec(folder)
	if !has {
		return "", "", false
	}
	if sp.Cwd != "" {
		if set, err := ccsettings.NewLocator(m.c.Layout(), runtime.GOOS).Files(sp.Cwd); err == nil {
			for _, c := range ccsettings.ReadAll(set) {
				var doc struct {
					Env map[string]any `json:"env"`
				}
				if !c.Exists || json.Unmarshal(c.Data, &doc) != nil {
					continue
				}
				for _, k := range claudetext.RemoteControlOffVars {
					if v, _ := doc.Env[k].(string); stopsRemoteControl(k, v) {
						return k, c.File.Path, true
					}
				}
			}
		}
	}
	for _, kv := range sp.Env {
		k, v, _ := strings.Cut(kv, "=")
		if slices.Contains(claudetext.RemoteControlOffVars, k) && stopsRemoteControl(k, v) {
			return k, sourceLoginShell, true
		}
	}
	return "", "", false
}

// stopsRemoteControl tells whether one of claudetext.RemoteControlOffVars set to v
// stops Remote Control.
func stopsRemoteControl(k, v string) bool {
	return v != "" && !(k == "ANTHROPIC_BASE_URL" && strings.Contains(v, "api.anthropic.com"))
}

// loginPolicyDetail names, in a hold's event, the refusals of the sign-in
// that the login read cannot see.
const loginPolicyDetail = "trusted devices or the organization's eligibility"

// ownCauses are the causes for which this module holds a folder until a person has acted,
// each the key of its event.
var ownCauses = []string{reasonRCEnv, reasonRCDisabled, reasonLoginInvalid}

// hold keeps the folder's service from being restarted for a cause only a
// person can fix, with one event; run is the one that showed it. One that was
// disabled meanwhile is not started anyway.
func (m *Module) hold(folder string, run facts.Run, reason, detail string) {
	if en, _ := m.c.Facts().Enabled(folder); !en {
		return
	}
	s := m.state(folder)
	first := s.needs == ""
	s.needs, s.needsDetail, s.needsRun, s.trial = reason, detail, run, false
	s.trialAt = m.c.Now().Add(trialStartInterval)
	m.c.Services().Hold(ipc.Folder(folder), reason)
	if s.pid != 0 {
		// The service cannot come online; stopped, it starts again with the
		// newest spec once the hold ends.
		s.stopAsked = s.pid
		m.c.Servers().Stop(folder)
	}
	if first {
		m.c.Log().Info("online.hold", "the folder is held for a cause only a person can fix", "folder", folder,
			"reason", reason, "detail", detail)
	}
	form := reason
	if reason == reasonRCDisabled && detail != "" {
		form = events.NeedsRemoteControlSetting
	}
	fields := map[string]string{"reason": reason, "detail": detail}
	switch reason {
	case reasonRCEnv:
		fields = map[string]string{"reason": reason, "variable": detail}
		if v, src, ok := m.offVarSource(folder); ok && v == detail {
			fields["source"] = src
			form = events.NeedsRemoteControlEnvSource
		} else if detail == "" {
			fields = map[string]string{"reason": reason}
			form = events.NeedsRemoteControlEnvUnknown
		}
	case reasonRCDisabled, reasonLoginInvalid:
	default:
		form = "" // a cause without its own wording
	}
	m.c.Emit(events.CodeFolderNeedsAction, events.Occurrence{Folder: folder, Key: reason, Form: form, Fields: fields})
	m.verdict(folder, judgement{State: StateNeedsAction, Reason: reason}, nil)
}

// recheck re-reads a held folder's cause: a variable that is gone ends the
// hold; a cause seen only by starting, one for which no variable was found
// among them, gets a trial start every trialStartInterval.
func (m *Module) recheck(folder string) {
	s := m.state(folder)
	if s.trial {
		return
	}
	if s.needs == reasonRCEnv {
		if _, has := m.c.Servers().Spec(folder); !has {
			return // the launch specification is not built yet; nothing to read the variable from
		}
		switch v, found := m.offVar(folder); {
		case found && v != s.needsDetail: // it is named from now on
			m.hold(folder, s.needsRun, reasonRCEnv, v)
			return
		case found:
			return
		case s.needsDetail != "":
			m.release(folder)
			return
		}
	}
	if s.needs == reasonRCDisabled && s.needsDetail == "" {
		// A hold taken up from an earlier warden carries no file; the file is
		// looked for before a trial start.
		s.needsDetail = m.rcOffSetting(folder)
	}
	if s.needs == reasonRCDisabled && s.needsDetail != "" {
		return // held by a settings file: re-read every coredecl.RecheckInterval and on ConfigChange, no trial start
	}
	if !m.c.Now().Before(s.trialAt) {
		s.trial = true
		s.trialAt = m.c.Now().Add(trialStartInterval)
		m.c.Log().Info("online.hold", "a trial start of a held folder", "folder", folder, "reason", s.needs)
		m.c.Services().Release(ipc.Folder(folder), s.needs)
	}
}

// release ends the module's hold of the folder; the event closes once the
// cause is gone (the folder online, or its variable removed).
func (m *Module) release(folder string) {
	s := m.state(folder)
	if s.needs == "" {
		return
	}
	reason := s.needs
	m.c.Services().Release(ipc.Folder(folder), reason)
	if !s.trial || s.verdict.State == StateOnline {
		m.c.Resolve(events.CodeFolderNeedsAction, folder, reason)
		m.c.Log().Info("online.hold", "the cause is gone; the hold ended", "folder", folder, "reason", reason)
	}
	s.needs, s.needsDetail, s.needsRun, s.trial = "", "", facts.Run{}, false
}

// signalConfigChange is the hook signal Claude Code sends when one of its
// settings files changed.
const signalConfigChange = decl.HookConfigChange

// settingDisableRC is the Claude Code setting that turns Remote Control off
// from any settings level.
const settingDisableRC = "disableRemoteControl"

// settingsTick re-reads the settings files every coredecl.RecheckInterval, and looks
// for servers that nestbox did not start.
func (m *Module) settingsTick() {
	defer m.c.At(m.c.Now().Add(coredecl.RecheckInterval), core.Judge, "online.settings", m.settingsTick)
	m.readSettings()
	m.lookElsewhere()
}

// readSettings holds every folder whose settings turn Remote Control off and
// releases the folders whose files no longer do. The files are read in a
// worker; the result is taken in the loop.
func (m *Module) readSettings() {
	var in []rcOffInput
	for _, folder := range m.c.Facts().Folders() {
		if en, _ := m.c.Facts().Enabled(folder); !en {
			continue
		}
		sp, has := m.c.Servers().Spec(folder)
		if !has {
			continue // the working folder is not known yet
		}
		in = append(in, m.rcOffInput(folder, sp.Cwd))
	}
	if len(in) == 0 {
		return
	}
	core.Go(m.c, "online.settings_read", 0, in, func(_ context.Context, in []rcOffInput) (map[string]string, error) {
		out := map[string]string{}
		for _, x := range in {
			out[x.Folder] = x.read()
		}
		return out, nil
	}, func(files map[string]string, _ error) {
		for folder, file := range files {
			if en, _ := m.c.Facts().Enabled(folder); !en {
				continue
			}
			s := m.state(folder)
			switch {
			case file != "" && (s.needs == "" || (s.needs == reasonRCDisabled && s.needsDetail != file)):
				m.hold(folder, s.run, reasonRCDisabled, file)
			case file == "" && s.needs == reasonRCDisabled && s.needsDetail != "":
				m.release(folder)
				m.verdict(folder, judgement{State: StateDown, Reason: reasonStopped}, nil)
			}
		}
	})
}

// rcOffInput is what reading a folder's disableRemoteControl needs, so the
// read can run outside the loop.
type rcOffInput struct {
	Folder, Cwd, Service string
	Layout               layout.Layout
}

func (m *Module) rcOffInput(folder, cwd string) rcOffInput {
	return rcOffInput{Folder: folder, Cwd: cwd, Service: m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts()), Layout: m.c.Layout()}
}

// rcOffSetting is the Claude Code settings file whose disableRemoteControl
// is true for the folder's service, the highest level that sets the key; ""
// when the key is not true.
func (m *Module) rcOffSetting(folder string) string {
	sp, ok := m.c.Servers().Spec(folder)
	if !ok {
		return ""
	}
	return m.rcOffInput(folder, sp.Cwd).read()
}

// read finds the file: the folder's levels as Claude Code reads them, the
// service settings file nestbox passes included.
func (x rcOffInput) read() string {
	if x.Cwd == "" {
		return ""
	}
	set, err := ccsettings.NewLocator(x.Layout, runtime.GOOS).Files(x.Cwd)
	if err != nil {
		return ""
	}
	set.Service = ccsettings.File{Scope: ccsettings.Service, Path: x.Service}
	v, ok := ccsettings.ReadEffective(set, "").Setting(settingDisableRC)
	if !ok || strings.TrimSpace(string(v.Value)) != "true" {
		return ""
	}
	return v.File.Path
}
