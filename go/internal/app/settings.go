package app

import (
	"fmt"

	"nestbox/internal/core/settingsfile"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
)

// loadSettings reads nestbox's three settings files, as last confirmed, from
// the data location with every key the program's modules declare, so the warden starts with
// what the files say. A value of a confirmed copy this version cannot use
// counts as not set and the rest applies; files that cannot be read or are not
// valid otherwise leave the warden on its defaults (nil): the reason goes to the log. The
// module that keeps the confirmed copies reports both to the user. Keys
// this version does not know are logged through unknown, which only the
// warden passes, so each is logged once per run and not by every hook run,
// command or tool process.
func loadSettings(lay layout.Layout, log *logx.Logger, unknown *settingsfile.UnknownKeys) *settings.Set {
	reg, err := programRegistry()
	if err != nil {
		return nil // the core reports the same fault when it starts
	}
	set, rep, err := loadConfirmed(reg, lay)
	if err != nil {
		log.WarnErr("warden.settings", logx.Code(err, "settings_unreadable"), "the settings files could not be read; the defaults are used")
		return nil
	}
	unknown.Note(log, rep)
	if unknown != nil {
		for _, p := range rep.Left {
			log.Warn("warden.settings", "setting_left_out", "a confirmed value cannot be used by this version and counts as not set", "problem", p.String())
		}
	}
	for _, p := range rep.Problems {
		log.Warn("warden.settings", "settings_invalid", "a settings file is not valid; the defaults are used", "problem", p.String())
	}
	return set
}

// loadConfirmed reads each settings file as last confirmed: the copy in
// state/confirmed/ when there is one (the one kept from before a conversion where
// a newer version wrote it), else the file itself. A direct edit that
// waits for its confirmation is not in force, and the processes that start
// before the module that keeps the copies must not act on it either.
func loadConfirmed(reg *settings.Registry, lay layout.Layout) (*settings.Set, settings.Report, error) {
	copies, raw, err := confirmedFiles(lay)
	if err != nil {
		return nil, settings.Report{}, err
	}
	set, rep := reg.ParseOver(copies, raw)
	return set, rep, nil
}

// confirmedFiles reads the texts loadConfirmed goes by: raw has every file
// there is, copies those of them that are confirmed copies.
func confirmedFiles(lay layout.Layout) (copies, raw map[settings.File][]byte, err error) {
	raw, copies = map[settings.File][]byte{}, map[settings.File][]byte{}
	for f, disk := range map[settings.File]string{settings.HostFile: lay.HostSettings(),
		settings.FoldersFile: lay.FolderSettings(), settings.RulesFile: lay.RulesSettings()} {
		b, ok, err := settings.ReadCopy(lay, f)
		if err == nil && ok {
			copies[f] = b
		} else if err == nil {
			b, ok, err = fsx.ReadIfExists(disk)
			b, _ = settings.ByHand(f, b) // the keeper of the copies converts the file itself, and logs the notes
		}
		if err != nil {
			return nil, nil, fmt.Errorf("reading %s: %w", f.Name(), err)
		}
		if ok {
			raw[f] = b
		}
	}
	return copies, raw, nil
}

// settingsOrDefaults is loadSettings for a role that always needs a value: the
// defaults of every key when the files cannot be used.
func settingsOrDefaults(lay layout.Layout, log *logx.Logger) *settings.Set {
	if set := loadSettings(lay, log, nil); set != nil {
		return set
	}
	if reg, err := programRegistry(); err == nil {
		if set, _ := reg.Parse(nil); set != nil {
			return set
		}
	}
	return nil
}

// programRegistry is the registry of every key the program's modules declare.
func programRegistry() (*settings.Registry, error) {
	var keys []decl.Key
	for _, d := range programDecls() {
		keys = append(keys, d.Keys()...)
	}
	return settings.NewRegistry(keys...)
}
