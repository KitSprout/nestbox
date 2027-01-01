package setup

import (
	"nestbox/internal/setup/entryfolder"
	"nestbox/internal/setup/entryplace"
)

// chooseEntry decides the entry's place before anything is written.
func (st *state) chooseEntry() (entryplace.Choice, error) {
	cfg := st.Cfg
	return entryplace.Choose(entryplace.Question{Layout: cfg.Layout, Reader: cfg.Reader, Given: cfg.Entry, Listed: cfg.Listed, Own: cfg.IsOwnText,
		LookAgain: !st.Registered() && !cfg.Platform.Supervised(),
		Steps:     []string{stepAnswers, stepEntry, rowSetupComplete}})
}

// theEntry is its folder with what this command has for it.
func (st *state) theEntry() entryfolder.Folder {
	return entryfolder.Folder{Layout: st.Cfg.Layout, Rec: st.rec, Own: st.Cfg.IsOwnText, Text: st.Cfg.EntryText, Terminal: st.Cfg.Terminal,
		Lines: st.Lines, Out: st.Out, Warn: st.Warn, Log: st.Cfg.Log, Tilde: st.Tilde}
}
