// Package disk is the files of the extensions: what an extension is by its folder (Look),
// how one is fetched and prepared, how its versions and data are put in their places and
// back, and its secret settings.
package disk

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"

	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// Look is the extension name of the row r, with its manifest and code as they are now.
// One that is broken has its Problem.
func Look(lay layout.Layout, h manifest.Host, name string, r extform.Row) *extform.Installed {
	x := extform.Of(lay, name, r)
	if x.Unread = r.Unread != ""; x.Unread {
		x.Problem = r.Unread
		return x
	}
	if x.Dir = r.Source.Address; r.Source.Kind != extform.FromFolder {
		x.Dir = lay.ExtensionVersion(name, r.Version)
	}
	look(x, h)
	if x.Manifest == nil {
		known(x, r)
	}
	if slices.Contains(h.Words, name) {
		x.Rests, x.Problem, x.Fix = true, manifest.NameTaken, fmt.Sprintf("run 'nestbox extensions remove %s', then add it again with --as <another name>", name)
	}
	if r.Unsettled != "" && x.Problem == "" {
		x.Problem = unsettledText(lay, name)
	}
	return x
}

// known fills in what the row r knows of the version and the purpose of an extension whose
// manifest does not read. The version of a fetched one is the record's.
func known(x *extform.Installed, r extform.Row) {
	version, brief := manifest.Said([]byte(r.Manifest))
	x.Version, x.Brief = cmp.Or(r.Version, x.Version, version), cmp.Or(x.Brief, brief)
}

// formerFix is what to do about an extension that is written for an interface which is served
// no more.
func formerFix(x *extform.Installed) string {
	update := fmt.Sprintf("run 'nestbox extensions update %s'", x.Name)
	if x.Record.Source.Kind == extform.FromFolder {
		return fmt.Sprintf("once it is written for interface %d, %s", manifest.Interface, update)
	}
	return update
}

// look reads the manifest and finds what keeps the extension from running.
func look(x *extform.Installed, h manifest.Host) {
	if _, err := os.Stat(x.Dir); err != nil {
		x.Problem = fmt.Sprintf("its folder %s is missing", x.Dir)
		return
	}
	m, err := manifest.Load(x.Dir, h)
	if err != nil {
		var me *manifest.ManifestError
		if x.Problem = err.Error(); errors.As(err, &me) {
			x.Rests, x.Asks, x.Version, x.Brief = me.Rests, me.Whole, me.Version, me.Brief
			if me.Former {
				x.Fix = formerFix(x)
			}
		}
		return
	}
	x.Manifest = m
	if un := m.Unmet(h); len(un) > 0 {
		x.Problem = un[0]
		return
	}
	if len(m.Environment) > 0 {
		if x.Env = m.Prepared(x.Dir, x.Record.Environment); x.Env == nil {
			x.Problem, x.Fix = manifest.EnvMissing, fmt.Sprintf("run 'nestbox extensions update %s'", x.Name)
			return
		}
	}
	for _, s := range m.Settings {
		if _, ok := x.Value(s); !ok && !s.Optional {
			x.Problem = fmt.Sprintf("the setting %q has no value", s.Key)
			x.Fix = fmt.Sprintf("run 'nestbox extensions set %s'", x.Name)
			return
		}
	}
}
