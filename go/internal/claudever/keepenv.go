package claudever

import (
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/logx"
)

// Whether a version can keep a service's environment without a first session
// is read once from its program file: when it is downloaded, in the worker
// that verifies it, so that it is known before the first switch to it; for
// the versions there from before, when the warden starts. A launch spec that
// is asked for before then waits (core.SpecDraft.KeepsEnvironment is nil).

// learnKeeps reads the version's program file in a worker unless its answer
// is known or on its way.
func (m *Module) learnKeeps(name string) {
	if _, asked := m.keeps[name]; asked || name == "" {
		return
	}
	m.keeps[name] = nil
	core.Go(m.c, "claudever.keeps", 0, m.c.Layout().ClaudeExe(name), claudecli.KeepsEnvironment, func(yes bool, err error) {
		m.setKeeps(name, yes, err)
		m.c.Services().InvalidateSpecs()
	})
}

// rereadKeeps forgets the version's answer once its program file was repaired,
// so the next launch spec asks for it again.
func (m *Module) rereadKeeps(name string) {
	delete(m.keeps, name)
	m.c.Services().InvalidateSpecs()
}

// setKeeps takes the answer. A file that cannot be read counts as one without
// the option: the entry then starts with a session, as before the option.
func (m *Module) setKeeps(name string, yes bool, err error) {
	m.keeps[name] = &yes
	switch {
	case err != nil:
		m.c.Log().WarnErr("claudever.keeps", logx.Code(err, "file_read"),
			"the Claude Code program file could not be read; the entry starts with a session on it", "version", name)
	case !yes:
		m.c.Log().Info("claudever.keeps",
			"this Claude Code version cannot keep an environment without a first session; the entry starts with one on it",
			"version", name)
	}
}
