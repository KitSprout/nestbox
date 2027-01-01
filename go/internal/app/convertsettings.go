package app

import (
	"errors"
	"slices"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/inbox/convert"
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
// next form, by what the inbox says of the lists of what comes into the sessions. The
// copies of the former form stay beside the new ones. A hand edit that waits for its confirmation still differs from its copy by the same.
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
			w, notes, err := convert.Former(c)
			if err != nil {
				return err
			}
			for _, n := range notes {
				c.Changed(settingsPath(settings.HostFile), n.Key, n.Text, !n.Quiet)
			}
			// The confirmed copies say of which form the settings are, so they are written
			// last: a conversion that is cut off before is made anew.
			copies, was := map[settings.File][]byte{}, map[settings.File][]byte{}
			for _, f := range settings.AllFiles {
				if copies[f], was[f], err = nextCopy(c, w, f); err != nil {
					return err
				}
			}
			for _, f := range settings.AllFiles {
				if err := convertFile(c, w, reg, f, copies); err != nil {
					return err
				}
			}
			for _, f := range settings.AllFiles {
				if was[f] == nil {
					continue
				}
				if err := errors.Join(c.Write(copyPath(settings.FormerCopy(f, 1)), was[f]), c.Write(copyPath(f.Name()), copies[f])); err != nil {
					return err
				}
			}
			return nil
		}}
}

// formerHost is the host whose recorded changes are converted; what there is to tell of
// it is told with the settings files.
func formerHost(c decl.Conversion) (settings.Former, error) {
	w, _, err := convert.Former(c)
	return w, err
}

// nextForm is the content of the settings file f in the next form, with what
// could not be kept as it was; one that somebody wrote in it already stays as it
// is.
func nextForm(w settings.Former, f settings.File, content []byte) ([]byte, []settings.Note, error) {
	if inNextForm(content) {
		return content, nil, nil
	}
	return w.Convert(f, content)
}

func inNextForm(content []byte) bool {
	form, err := settings.FormatOf(content)
	return err == nil && form == 2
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

// nextCopy is the confirmed copy of f in the next form, nil where there is none, and
// what it was, nil where it is to stay as it is.
func nextCopy(c decl.Conversion, w settings.Former, f settings.File) (next, was []byte, err error) {
	path := copyPath(f.Name())
	old, ok, err := c.Read(path)
	if err != nil || !ok {
		return nil, nil, err
	}
	c.Count(path, settings.Count(old))
	if inNextForm(old) {
		return old, nil, nil // the copy kept of the former form, if there is one, stays the one of then
	}
	next, notes, err := nextForm(w, f, old)
	if err != nil {
		c.Changed(path, "", f.Name()+" could not be read ("+err.Error()+") and stays as it is.", true)
		return old, nil, nil
	}
	for _, n := range notes {
		c.Changed(path, n.Key, n.Text, false) // the file, which is the user's, tells it
	}
	return next, old, nil
}

// convertFile converts the settings file f. One that this program would not
// read is kept in config/rejected/, and the confirmed copy, which was in force
// all the while, takes its place.
func convertFile(c decl.Conversion, w settings.Former, reg *settings.Registry, f settings.File, copies map[settings.File][]byte) error {
	path := settingsPath(f)
	old, ok, err := c.Read(path)
	if err != nil || !ok {
		return err
	}
	c.Count(path, settings.Count(old))
	next, notes, err := nextForm(w, f, old)
	if err != nil && copies[f] == nil {
		c.Changed(path, "", f.Name()+" could not be read ("+err.Error()+") and stays as it is.", true)
		return nil
	}
	why := ""
	if err != nil {
		why = err.Error()
	} else if copies[f] != nil {
		if !inNextForm(old) {
			why = w.Refused(f, old)
		}
		if why == "" {
			why = unread(reg, f, next, copies)
		}
	}
	if why == "" {
		for _, n := range notes {
			c.Changed(path, n.Key, n.Text, !n.Quiet)
		}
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
