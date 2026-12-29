// Package extension is what an installed extension is, beside what the module
// extensions keeps of each (Row): its manifest and code as they lie on the disk, how it
// stands, and how a command of it runs the same way for every caller. It fetches and
// prepares extensions for the command line. What an extension says of itself is read by
// package manifest. It asks nothing of the user.
package extension

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/placing"
)

// Kinds of a source.
const (
	FromFolder = "folder" // runs in a folder of the user's
	FromGit    = "git"    // a version fetched from a repository
)

// Source is where an extension came from.
type Source struct {
	Kind    string `json:"kind"`
	Address string `json:"address"` // the folder's path or the repository's address
}

// Allowed is what the user allowed for one action.
type Allowed struct {
	// All lets the service sessions of every folder run it, Folders those of
	// the folders named.
	All     bool     `json:"all,omitempty"`
	Folders []string `json:"folders,omitempty"`
}

// In says whether a service session of folder may run the action.
func (a Allowed) In(folder string) bool {
	return folder != "" && (a.All || slices.Contains(a.Folders, folder))
}

// Record is what is chosen for an installed extension and which version runs: what a
// change of it writes.
type Record struct {
	Source  Source `json:"source"`
	Version string `json:"version,omitempty"` // the version that runs; "" for a folder's
	// Previous is the version before the last update, which --back makes
	// current again; "" when there is none.
	Previous string `json:"previous,omitempty"`
	// Environment is the entry of the manifest's environment the version was
	// prepared with, PreviousEnvironment the previous version's; "" when none.
	Environment         string `json:"environment,omitempty"`
	PreviousEnvironment string `json:"previous_environment,omitempty"`
	// Settings are the values the user gave, by key.
	Settings map[string]string `json:"settings"`
	// Allowed is what Claude may run, by the action's name.
	Allowed map[string]Allowed `json:"allowed"`
	// Messages is what the user chose for its messages; nil when it has none.
	Messages *Sending `json:"messages,omitempty"`
	// Report is what the user chose for the report of the host; nil when the
	// user was not asked.
	Report *manifest.ReportChoice `json:"report,omitempty"`
	// HealthEvery is how often its health check runs by itself, 0 for when it is looked at.
	HealthEvery time.Duration `json:"health_every,omitempty"`
	// ServiceOff says the user turned its background service off.
	ServiceOff bool `json:"service_off,omitempty"`
	// ServiceAsked says the user was asked about its background service, at
	// the add or in nestbox extensions set: one that its folder gains later
	// does not run until then.
	ServiceAsked bool      `json:"service_asked,omitempty"`
	Added        time.Time `json:"added"`
}

// Row is all that nestbox keeps of an installed extension. Only the module extensions
// writes it.
type Row struct {
	Record
	// Revision rises with each change of the record; BuiltFrom is the one that the launch
	// spec which the keeper has of its background service was built from.
	Revision  int64 `json:"revision"`
	BuiltFrom int64 `json:"built_from,omitempty"`
	// Credential is the hash of the credential by which the extension proves who it is,
	// whatever it asks for; "" while it has none (Known).
	Credential string `json:"-"`
	// Failure is why the last item was not taken; "" when it was.
	Failure string `json:"failure,omitempty"`
	// Unread is why the record that an earlier version kept of it could not be read:
	// nothing else is known of it then.
	Unread string `json:"unread,omitempty"`
	// Unsettled is where the folders of its data were left by a change that was cut off
	// under an earlier version, until that is settled (Settling).
	Unsettled string `json:"unsettled,omitempty"`
	// Moving notes a move of its data while it lasts (BeginMove).
	Moving string `json:"moving,omitempty"`
	// Says is what it last said of itself.
	Says Says `json:"says,omitzero"`
	// Manifest is its manifest as it was last taken up, by an add, a set or an update.
	Manifest string `json:"-"`
}

// Stand is how the extension stands by what others know of it: the module extensions
// fills it in where it is shown.
type Stand struct {
	Service ServiceNote
	Report  ReportNote
	Health  HealthNote
	Page    string // where its service says that its page is; "" while it has not said it
}

// Installed is one installed extension.
type Installed struct {
	Name   string // as it is installed
	Record Record
	// Revision is that of the record, Failure as the row has it.
	Revision int64
	Failure  string
	Stand    Stand
	// Unread says that the record cannot be read; what Record holds then counts
	// for nothing.
	Unread   bool
	Dir      string             // where its manifest and code are
	Manifest *manifest.Manifest // nil when it cannot be read
	// Env is the entry of the manifest's environment its commands run with;
	// nil when there is none.
	Env *manifest.Environment
	// Problem is why none of its commands runs: the record or the manifest
	// cannot be read, something it needs is missing, or a setting has no
	// value. Fix is what to do about it, "" when the problem says so.
	Problem, Fix string
	// Rests says that nothing of it may be run, also not what is kept of it from
	// before: its manifest is of another number than interface 1 and cannot be
	// used, or asks for something that this nestbox does not run, or its name is a
	// command of nestbox's own.
	Rests bool
	// Asks is its manifest while it rests for what this nestbox does not run yet: what its
	// program asks of nestbox is answered by it.
	Asks *manifest.Manifest
	lay  layout.Layout
	// secrets, when not nil, are the secret settings that have a value: for one that
	// is not looked at on the disk.
	secrets map[string]bool
}

// Docs is where the extension's documentation is: an address, or the full
// path of a file in its folder; "" when it names none.
func (x *Installed) Docs() string {
	switch {
	case x.Manifest == nil:
		return ""
	case strings.HasPrefix(x.Manifest.Docs, "./"):
		return filepath.Join(x.Dir, x.Manifest.Docs)
	}
	return x.Manifest.Docs
}

// Told is an extension that the warden tells of, for whoever shows its menu: with the
// row r, the text of its manifest, "" for none, and the secret settings that have a
// value. No file of it is looked at.
func Told(home, version, name string, r Row, text string, secrets []string) *Installed {
	x := &Installed{Name: name, Record: r.Record, Revision: r.Revision, Failure: r.Failure, lay: layout.Layout{Home: home}, secrets: map[string]bool{}}
	for _, k := range secrets {
		x.secrets[k] = true
	}
	if m, err := manifest.Parse([]byte(text), version); err == nil && text != "" {
		x.Manifest = m
	}
	return x
}

// HeldSecrets are the secret settings of the extension that have a value, by their keys.
func (x *Installed) HeldSecrets() []string {
	var out []string
	if x.Manifest != nil {
		for _, s := range x.Manifest.Settings {
			if _, ok := x.Value(s); ok && s.Secret {
				out = append(out, s.Key)
			}
		}
	}
	return out
}

// ErrNotInstalled says no extension has the name.
var ErrNotInstalled = errors.New("no extension has this name")

// ErrChanged says the extension was changed by another command meanwhile.
var ErrChanged = errors.New("it was changed by another command meanwhile; try again")

// Look is the extension name of the row r, with its manifest and code as they are now.
// One that is broken has its Problem.
func Look(lay layout.Layout, h manifest.Host, name string, r Row) *Installed {
	x := &Installed{Name: name, lay: lay, Record: r.Record, Revision: r.Revision, Failure: r.Failure}
	if x.Unread = r.Unread != ""; x.Unread {
		x.Problem = r.Unread
		return x
	}
	if x.Dir = r.Source.Address; r.Source.Kind != FromFolder {
		x.Dir = lay.ExtensionVersion(name, r.Version)
	}
	x.look(h)
	if slices.Contains(h.Words, name) {
		x.Rests, x.Problem, x.Fix = true, manifest.NameTaken, fmt.Sprintf("run 'nestbox extensions remove %s', then add it again with --as <another name>", name)
	}
	if r.Unsettled != "" && x.Problem == "" {
		x.Problem = unsettledText(lay, name)
	}
	return x
}

// Found is the extension as another nestbox is asked whether it runs there.
func (x *Installed) Found() placing.Installed {
	e := placing.Installed{Name: x.Name, Version: x.Record.Version, Dir: x.Dir, Problem: x.Problem}
	if x.Record.Source.Kind == FromFolder {
		e.InPlace = x.Record.Source.Address
		if x.Manifest != nil {
			e.Version = x.Manifest.Version
		}
	}
	return e
}

// look reads the manifest and finds what keeps the extension from running.
func (x *Installed) look(h manifest.Host) {
	if _, err := os.Stat(x.Dir); err != nil {
		x.Problem = fmt.Sprintf("its folder %s is missing", x.Dir)
		return
	}
	m, err := manifest.Load(x.Dir, h)
	if err != nil {
		var me *manifest.ManifestError
		if x.Problem = err.Error(); errors.As(err, &me) {
			x.Rests, x.Asks = me.Rests, me.Whole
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

// Silent says why the extension may not send nor say anything of messages now,
// whatever is kept of it: it rests, or its messages are passed over. "" when it
// may.
func (x *Installed) Silent() string {
	if x.Rests {
		return x.Problem
	}
	return x.passedOver(manifest.MessagesCapability.Name)
}

// passedOver says that a capability it asks for was passed over; "" when it was
// not.
func (x *Installed) passedOver(capability string) string {
	if x.Manifest == nil || !slices.Contains(x.Manifest.Skipped, capability) {
		return ""
	}
	return "it asks for " + manifest.SkippedText([]string{capability})
}

// Unusable is why none of its commands runs, with what to do about it; "" when they
// do.
func (x *Installed) Unusable() string {
	if x.Problem != "" && x.Fix != "" {
		return x.Problem + "; " + x.Fix
	}
	return x.Problem
}

// State is ok, or problem with the first reason that holds, by how much each holds up:
// everything the extension does; what goes through its background service; nothing, as
// what its health check says and an item or a report that it did not take; and a command
// of which the program is missing or that is turned off, that command.
func (x *Installed) State(h manifest.Host) (state, reason string) {
	if why := x.Unusable(); why != "" {
		return "problem", why
	}
	r := manifest.CheckPrepared(x.Dir, h, x.Record.Environment)
	why := slices.Clone(r.Problems[:len(r.Problems)-r.Missing])
	why = append(why, x.keepsEnding(), x.mute(), x.unwell())
	if x.Failure != "" {
		why = append(why, "a message could not be handed to it: "+x.Failure)
	}
	why = append(append(append(why, x.NotTaken()), r.Problems[len(r.Problems)-r.Missing:]...), r.Warnings...)
	for _, s := range why {
		if s != "" {
			return "problem", s
		}
	}
	return "ok", ""
}

// Value is a setting's value in force: the one the user gave, else the
// default; false when it has none. A value given that the manifest no longer
// takes counts as none. A secret's is the path of the file that holds it,
// false while the file is missing or empty.
func (x *Installed) Value(s manifest.Setting) (string, bool) {
	if s.Secret && x.secrets != nil {
		return KeptSecret, x.secrets[s.Key]
	}
	if s.Secret {
		path := x.SecretFile(s.Key)
		info, err := os.Stat(path)
		return path, err == nil && info.Size() > 0
	}
	if v, ok := x.Record.Settings[s.Key]; ok && s.Check(v) == nil {
		return v, true
	}
	if s.Default != nil {
		return s.Full(*s.Default, x.lay.Home, x.lay.Home), true
	}
	if s.Type == manifest.TypeSwitch {
		return manifest.Off, true
	}
	return "", false
}

// With is the extension as it would be with the manifest m and the record
// rec, as for another version.
func (x *Installed) With(m *manifest.Manifest, rec Record) *Installed {
	y := *x
	y.Manifest, y.Record, y.Problem, y.Fix, y.Rests, y.Env = m, rec, "", "", false, m.Env(rec.Environment)
	return &y
}

// SecretFile is the file that holds the secret setting key.
func (x *Installed) SecretFile(key string) string {
	return filepath.Join(x.lay.ExtensionSecrets(x.Name), key)
}

// KeptSecret stands, among the values given, for a secret that keeps the
// value it has.
const KeptSecret = "\x00kept"
