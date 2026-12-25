package sysservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"nestbox/internal/fsx"
)

// State is what the check found for one start-at-boot file.
type State int

const (
	Match   State = iota // the file is what install wrote
	Missing              // the file does not exist
	Changed              // the file differs from what install wrote
	// Outdated: the file is as recorded, by an earlier version of nestbox;
	// this one writes another content.
	Outdated
)

func (s State) String() string {
	switch s {
	case Match:
		return "match"
	case Missing:
		return "missing"
	case Changed:
		return "changed"
	case Outdated:
		return "outdated"
	}
	return fmt.Sprintf("State(%d)", int(s))
}

// Finding is the check's result for one file.
type Finding struct {
	File  File
	State State
}

// Recorded maps a start-at-boot file's path to the SHA-256 of its content that
// was recorded at install. A file with no entry is not checked (the boot
// service, when the user did not accept it).
type Recorded map[string]string

// Check compares each recorded start-at-boot file with its recorded SHA-256
// and returns one finding per recorded file, in the order of Files.
func (m *Manager) Check(spec Spec, rec Recorded) ([]Finding, error) {
	var out []Finding
	for _, f := range m.b.files(spec) {
		want, ok := rec[f.Path]
		if !ok {
			continue
		}
		data, exists, err := fsx.ReadIfExists(f.Path)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", f.Path, err)
		}
		st := Match
		switch {
		case !exists:
			st = Missing
		case bytes.Equal(data, f.Content):
			if f.Restorable && Hash(data) != want { // written anew, not yet recorded
				st = Outdated
			}
		case Hash(data) != want:
			st = Changed
		case f.Restorable:
			st = Outdated
		}
		out = append(out, Finding{File: f, State: st})
	}
	return out, nil
}

// ErrNotRestorable is returned by Restore for a file that needs administrator
// rights; the caller records an event that asks for a new install.
var ErrNotRestorable = errors.New("system service: the file needs administrator rights to be put back")

// Restore writes f's content back and makes the system service manager know it, as
// install wrote it. The service is not restarted. The write goes through the
// same atomic rule as every nestbox file.
func (m *Manager) Restore(ctx context.Context, f Finding) error {
	if !f.File.Restorable {
		return ErrNotRestorable
	}
	mode := f.File.Mode
	if mode == 0 {
		mode = 0o644
	}
	if err := os.MkdirAll(filepath.Dir(f.File.Path), 0o755); err != nil {
		return err
	}
	if err := fsx.WriteFile(f.File.Path, f.File.Content, mode); err != nil {
		return err
	}
	return m.b.reload(ctx, f.State != Outdated)
}
