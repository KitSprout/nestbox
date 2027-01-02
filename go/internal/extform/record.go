// Package extform is what an installed extension is to whoever shows it, asks about it or
// answers about it: what was chosen for it and how it stands (Installed, Record, Row), the
// words that both a menu and an answer use, and the forms of the operations on extensions.
// The list of the extensions that can be added by name lies with it. Of an
// extension's files it reads its credential alone, and whether a secret setting has a
// value; the rest is for the module extensions. What an extension says of itself is read by
// package manifest.
package extform

import (
	"os"
	"path/filepath"
	"slices"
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
	// Fetch is what the user chose for the runs that look for messages; nil when the user
	// was not asked.
	Fetch *manifest.FetchChoice `json:"fetch,omitempty"`
	// HealthEvery is how often its health check runs by itself, 0 for when it is looked at.
	HealthEvery time.Duration `json:"health_every,omitempty"`
	// ServiceOff says its background service is off: the user turned it off, or its manifest
	// has it so at first.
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
	// under an earlier version, until that is settled.
	Unsettled string `json:"unsettled,omitempty"`
	// Moving notes a move of its data while it lasts.
	Moving string `json:"moving,omitempty"`
	// Says is what it last said of itself.
	Says Says `json:"says,omitzero"`
	// Fetched is how far the runs that look for messages are.
	Fetched Fetched `json:"fetched,omitzero"`
	// Manifest is its manifest as it was last taken up, by an add, a set or an update.
	Manifest string `json:"-"`
}

// Stand is how the extension stands by what others know of it: the module extensions
// fills it in where it is shown.
type Stand struct {
	Service ServiceNote
	Report  ReportNote
	Fetch   FetchNote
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
	// before: its manifest cannot be used, or asks for something that this nestbox does not
	// run, or its name is a command of nestbox's own.
	Rests bool
	// Asks is its manifest while it rests for what this nestbox does not run yet: what its
	// program asks of nestbox is answered by it.
	Asks *manifest.Manifest
	// Version and Brief are its version and what it is for where Manifest is nil, as far as
	// its record, that file or the manifest it was last taken up with say them.
	Version, Brief string
	lay            layout.Layout
	// secrets, when not nil, are the secret settings that have a value: for one that
	// is not looked at on the disk.
	secrets map[string]bool
}

// Home is the user's home folder, from which its paths are shown.
func (x *Installed) Home() string { return x.lay.Home }

// Told is an extension that the warden tells of, for whoever shows its menu: with the
// row r, the text of its manifest, "" for none, and the secret settings that have a
// value. No file of it is looked at.
func Told(home, version, name string, r Row, text string, secrets []string) *Installed {
	x := Of(layout.Layout{Home: home}, name, r)
	x.secrets = map[string]bool{}
	for _, k := range secrets {
		x.secrets[k] = true
	}
	if m, err := manifest.Parse([]byte(text), version); err == nil && text != "" {
		x.Manifest = m
	}
	return x
}

// Of is the extension name of the row r, before any file of it is looked at.
func Of(lay layout.Layout, name string, r Row) *Installed {
	return &Installed{Name: name, lay: lay, Record: r.Record, Revision: r.Revision, Failure: r.Failure}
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

// Unusable is why none of its commands runs, with what to do about it; "" when they
// do.
func (x *Installed) Unusable() string {
	if x.Problem != "" && x.Fix != "" {
		return x.Problem + "; " + x.Fix
	}
	return x.Problem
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
