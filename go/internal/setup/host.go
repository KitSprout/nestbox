package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
)

// hostNameKey is the host's name in host.toml.
const hostNameKey = "host_name"

// runHostName writes the host's name into host.toml, so addresses
// and service names stay the same if the hostname changes later. A name the
// file already has is left as it is, and so is the file when no name was
// given.
func runHostName(_ context.Context, st *state) error {
	name := st.cfg.HostName
	if name == "" {
		return nil
	}
	path := st.cfg.Layout.HostSettings()
	src, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		src = settings.NewFile(settings.HostFile)
	case err != nil:
		return fmt.Errorf("reading host.toml: %w", err)
	}
	var doc map[string]any
	if _, err := toml.Decode(string(src), &doc); err != nil {
		return fmt.Errorf("host.toml does not parse: %w", err)
	}
	if _, has := doc[hostNameKey]; has {
		return nil
	}
	out, err := settings.SetText(src, settings.HostFile, "", hostNameKey, fmt.Sprintf("%q", name))
	if err != nil {
		return err
	}
	if bytes.Equal(src, out) {
		return nil
	}
	if err := fsx.EnsureDir(filepath.Dir(path)); err != nil {
		return err
	}
	return fsx.WriteFile(path, out, layout.FileMode)
}

// hostName is the name this host has in addresses: the one
// host.toml holds, else the one install was given.
func (st *state) hostName() string {
	var doc struct {
		Name string `toml:"host_name"`
	}
	if src, err := os.ReadFile(st.cfg.Layout.HostSettings()); err == nil {
		if _, err := toml.Decode(string(src), &doc); err == nil && doc.Name != "" {
			return doc.Name
		}
	}
	return st.cfg.HostName
}
