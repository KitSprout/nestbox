package app

import (
	"slices"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// The settings files and the confirmed copies by their paths in the data
// location.
func settingsPath(f settings.File) string { return "config/" + f.Name() }
func copyPath(name string) string         { return "state/confirmed/" + name }

// rejectedPath is where a settings file that does not read is kept by the
// conversion that made the copy set. The name comes from the set's, so that the
// set knows it before.
func rejectedPath(set string, f settings.File) string {
	return "config/rejected/" + strings.TrimPrefix(set, "set-") + "-unreadable-" + f.Name()
}

// convertSettings brings the settings files and their confirmed copies to the
// next form. The copies of the former form stay beside the new ones. A hand
// edit that waits for its confirmation still differs from its copy by the same.
func convertSettings() decl.Converter {
	return decl.Converter{Format: settings.FormatName, From: 1,
		Converts: settingsPaths(settingsPath, func(f settings.File) string { return copyPath(f.Name()) }),
		Makes: func(set string) []string {
			return settingsPaths(func(f settings.File) string { return copyPath(settings.FormerCopy(f, 1)) },
				func(f settings.File) string { return rejectedPath(set, f) })
		},
		Run: func(c decl.Conversion) error {
			reg, err := programRegistry()
			if err != nil {
				return err
			}
			copies := map[settings.File][]byte{}
			for _, f := range settings.AllFiles {
				if copies[f], err = convertCopy(c, f); err != nil {
					return err
				}
			}
			for _, f := range settings.AllFiles {
				if err := convertFile(c, reg, f, copies); err != nil {
					return err
				}
			}
			return nil
		}}
}

// nextForm is a settings file's content in the next form; one that somebody
// wrote in it already stays as it is.
func nextForm(content []byte) ([]byte, error) {
	if form, err := settings.FormatOf(content); err == nil && form == 2 {
		return content, nil
	}
	return settings.Convert(content, 1)
}

func settingsPaths(of ...func(settings.File) string) []string {
	var out []string
	for _, p := range of {
		for _, f := range settings.AllFiles {
			out = append(out, p(f))
		}
	}
	return out
}

// convertCopy converts the confirmed copy of f and gives its new content, nil
// where there is none.
func convertCopy(c decl.Conversion, f settings.File) ([]byte, error) {
	path := copyPath(f.Name())
	old, ok, err := c.Read(path)
	if err != nil || !ok {
		return nil, err
	}
	c.Count(path, settings.Count(old))
	next, err := nextForm(old)
	if err != nil {
		c.Changed(path, "", f.Name()+" could not be read ("+err.Error()+") and stays as it is.", true)
		return old, nil
	}
	if err := c.Write(copyPath(settings.FormerCopy(f, 1)), old); err != nil {
		return nil, err
	}
	return next, c.Write(path, next)
}

// convertFile converts the settings file f. One that this program would not
// read is kept in config/rejected/, and the confirmed copy, which was in force
// all the while, takes its place.
func convertFile(c decl.Conversion, reg *settings.Registry, f settings.File, copies map[settings.File][]byte) error {
	path := settingsPath(f)
	old, ok, err := c.Read(path)
	if err != nil || !ok {
		return err
	}
	c.Count(path, settings.Count(old))
	next, err := nextForm(old)
	if err != nil && copies[f] == nil {
		c.Changed(path, "", f.Name()+" could not be read ("+err.Error()+") and stays as it is.", true)
		return nil
	}
	why := ""
	if err != nil {
		why = err.Error()
	} else if copies[f] != nil {
		why = unread(reg, f, next, copies)
	}
	if why == "" {
		return c.Write(path, next)
	}
	kept := rejectedPath(c.Set(), f)
	if err := c.Write(kept, old); err != nil {
		return err
	}
	c.Changed(path, "", f.Name()+" could not be read ("+why+"). The settings in force took its place; the file is kept as "+
		c.Place(kept)+".", true)
	return c.Write(path, copies[f])
}

// unread says why f does not read with content beside the copies in force, ""
// when it does.
func unread(reg *settings.Registry, f settings.File, content []byte, copies map[settings.File][]byte) string {
	raw := map[settings.File][]byte{}
	for g, b := range copies {
		raw[g] = b
	}
	raw[f] = content
	set, rep := reg.ParseOver(copies, raw)
	if set != nil {
		return ""
	}
	i := slices.IndexFunc(rep.Problems, func(p settings.Problem) bool { return p.File == f })
	if i < 0 {
		return ""
	}
	if p := rep.Problems[i]; p.Key != "" {
		return p.Key + ": " + p.Reason
	}
	return rep.Problems[i].Reason
}
