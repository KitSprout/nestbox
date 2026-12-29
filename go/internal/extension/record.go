// Package extension keeps the record of the extensions that are installed,
// fetches and prepares them, and runs a command the same way for every caller
// (the command line and the tool process). What an extension says of itself is
// read by package manifest. It asks nothing of the user and needs no warden.
package extension

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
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
	// ByHand lets sessions the user opens with claude run it by its command.
	ByHand bool `json:"by_hand,omitempty"`
}

// In says whether a service session of folder may run the action.
func (a Allowed) In(folder string) bool {
	return folder != "" && (a.All || slices.Contains(a.Folders, folder))
}

// Record is what nestbox keeps of an installed extension.
type Record struct {
	V       int    `json:"v"`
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
	// ServiceOff says the user turned its background service off.
	ServiceOff bool `json:"service_off,omitempty"`
	// ServiceAsked says the user was asked about its background service, at
	// the add or in nestbox extensions set: one that its folder gains later
	// does not run until then.
	ServiceAsked bool      `json:"service_asked,omitempty"`
	Added        time.Time `json:"added"`
}

const recordForm = 1

// Installed is one installed extension.
type Installed struct {
	Name   string // as it is installed
	Record Record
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
	// used, or asks for something that this nestbox does not run yet.
	Rests bool
	lay   layout.Layout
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

// ErrNotInstalled says no extension has the name.
var ErrNotInstalled = errors.New("no extension has this name")

// Open reads the installed extension name. The error is ErrNotInstalled or
// nil: one that is broken is returned with its Problem.
func Open(lay layout.Layout, h manifest.Host, name string) (*Installed, error) {
	if manifest.CheckName(name) != nil {
		return nil, ErrNotInstalled
	}
	b, ok, err := fsx.ReadIfExists(lay.ExtensionRecord(name))
	if err == nil && !ok {
		return nil, ErrNotInstalled
	}
	x := &Installed{Name: name, lay: lay}
	if err == nil {
		err = json.Unmarshal(b, &x.Record)
	}
	x.Unread = err != nil
	if err != nil || x.Record.V > recordForm {
		x.Problem = fmt.Sprintf("its record %s cannot be read", lay.ExtensionRecord(name))
		return x, nil
	}
	if x.Dir = x.Record.Source.Address; x.Record.Source.Kind != FromFolder {
		x.Dir = lay.ExtensionVersion(name, x.Record.Version)
	}
	x.look(h)
	return x, nil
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
		x.Problem, x.Rests = err.Error(), errors.As(err, &me) && me.Rests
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

// State is ok, or problem with its reason: one that keeps every command from
// running, a program that is missing, commands that are turned off, or an
// item of the inbox or a report it did not take, or a background service
// that keeps ending, which hold up nothing else.
func (x *Installed) State(h manifest.Host) (state, reason string) {
	if why := x.Unusable(); why != "" {
		return "problem", why
	}
	r := manifest.CheckPrepared(x.Dir, h, x.Record.Environment)
	for _, why := range append(r.Problems, r.Warnings...) {
		return "problem", why
	}
	var why []string
	if s := lastFailure(x.lay, x.Name); s != "" {
		why = append(why, "a message could not be handed to it: "+s)
	}
	if s := x.NotTaken(); s != "" {
		why = append(why, s)
	}
	if s := x.keepsEnding(); s != "" {
		why = append(why, s)
	}
	if x.ServiceHeld() {
		why = append(why, x.heldText())
	}
	if len(why) > 0 {
		return "problem", strings.Join(why, "; ")
	}
	return "ok", ""
}

// Value is a setting's value in force: the one the user gave, else the
// default; false when it has none. A value given that the manifest no longer
// takes counts as none. A secret's is the path of the file that holds it,
// false while the file is missing or empty.
func (x *Installed) Value(s manifest.Setting) (string, bool) {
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

// Save writes the extension's record.
func Save(lay layout.Layout, name string, r Record) error {
	r.V = recordForm
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := fsx.EnsureDir(lay.Extension(name)); err != nil {
		return err
	}
	return fsx.WriteFile(lay.ExtensionRecord(name), append(b, '\n'), layout.FileMode)
}

// List reads every installed extension, by name; none when their folder cannot be
// listed.
func List(lay layout.Layout, h manifest.Host) []*Installed {
	out, _ := ReadAll(lay, h)
	return out
}

// ReadAll is List that says when the extensions' folder is there and cannot be
// listed.
func ReadAll(lay layout.Layout, h manifest.Host) ([]*Installed, error) {
	entries, err := os.ReadDir(lay.Extensions())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Installed
	for _, e := range entries {
		if x, err := Open(lay, h, e.Name()); err == nil {
			out = append(out, x)
		}
	}
	return out, nil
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

// SaveSecrets writes the secrets among settings, the values given by key,
// each to a file of its own that only the user can read, and gives the
// other values. A secret not given, or given as KeptSecret, is not touched.
func SaveSecrets(lay layout.Layout, name string, m *manifest.Manifest, settings map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range settings {
		out[k] = v
	}
	dir := lay.ExtensionSecrets(name)
	for _, s := range m.Settings {
		if !s.Secret {
			continue
		}
		v, given := out[s.Key]
		delete(out, s.Key)
		path := filepath.Join(dir, s.Key)
		if !given || v == KeptSecret {
			continue
		}
		if err := fsx.EnsureDir(dir); err != nil {
			return nil, err
		}
		if err := fsx.WriteFile(path, []byte(v), layout.FileMode); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SaveWith writes the extension's record with the manifest m, its secret
// settings apart (SaveSecrets).
func SaveWith(lay layout.Layout, name string, rec Record, m *manifest.Manifest) error {
	settings, err := SaveSecrets(lay, name, m, rec.Settings)
	if err != nil {
		return err
	}
	rec.Settings = settings
	return Save(lay, name, rec)
}
