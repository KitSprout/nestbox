package switchlog

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// MoveLinks points the links that follow the version in use at version, where
// they do not name it yet: bin/nestbox, which the system service manager
// starts, and the fixed path of the plugin's marketplace. Each is replaced in
// one step, never removed first; the second is tried also when the first
// fails.
func MoveLinks(lay layout.Layout, version string) (bin, market error) {
	return moveLink(lay.Bin(), lay.NestboxExe(version)), moveLink(lay.PluginMarket(), lay.NestboxDir(version))
}

func moveLink(link, target string) error {
	if now, err := os.Readlink(link); err == nil && now == target {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(link), layout.DirMode); err != nil {
		return err
	}
	tmp := link + ".switch"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	fsx.SyncDir(filepath.Dir(link)) // before anything is written that says so
	return nil
}
