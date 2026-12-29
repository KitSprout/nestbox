package setup

import (
	"nestbox/internal/setup/entryfolder"
	"nestbox/internal/setup/entryplace"
)

// chooseEntry decides the entry's place before anything is written.
func (st *state) chooseEntry() (entryplace.Choice, error) {
	cfg := st.cfg
	return entryplace.Choose(entryplace.Question{Layout: cfg.Layout, Reader: cfg.Reader, Given: cfg.Entry, Listed: cfg.Listed, Own: cfg.ownText,
		LookAgain: !st.registered() && !cfg.Platform.Supervised(),
		Steps:     []string{stepAnswers, stepEntry, rowSetupComplete}})
}

// theEntry is its folder with what this command has for it.
func (st *state) theEntry() entryfolder.Folder {
	return entryfolder.Folder{Layout: st.cfg.Layout, Rec: st.rec, Own: st.cfg.ownText, Text: st.cfg.EntryText, Terminal: st.cfg.Terminal,
		Lines: st.lines, Out: st.out, Warn: st.warn, Log: st.cfg.Log, Tilde: st.tilde}
}
