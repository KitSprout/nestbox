package plugin

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"nestbox/internal/ccsettings"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// The local Claude Code marketplace that sessions opened by hand load the
// plugin from, when the user turns that on: Claude Code's own commands add
// the marketplace by its fixed path and install the plugin from it, which
// writes the user's Claude Code settings. The path is a link to the folder of
// the version in use, which holds the marketplace's file beside the plugin,
// so Claude Code reads the files of the version in use in place and its
// settings never change with an update.
const (
	// MarketName is the marketplace's name, as Claude Code's settings key it.
	MarketName = ccsettings.HandMarket
	// PluginID is the plugin as Claude Code's enabledPlugins keys it.
	PluginID = ccsettings.HandPluginID
)

// marketFile is the marketplace's file in a version's folder: one plugin,
// the version's plugin folder beside it.
func marketFile() []byte {
	b, _ := json.MarshalIndent(map[string]any{
		"name":  MarketName,
		"owner": map[string]string{"name": "Nestbox"},
		"plugins": []map[string]string{{"name": pluginName, "source": "./" + handPlugin,
			"description": handDescription}},
	}, "", "  ")
	return append(b, '\n')
}

// handPlugin is the folder, in a version's folder, of the plugin that
// sessions opened by hand load: the tools and the help, and no hook. Its tool
// process runs bin/nestbox, not the version's own executable: the version that
// such a session started under may be swept after an update while it is still
// open.
const (
	handPlugin      = "hand-plugin"
	handDescription = "Nestbox's tools in the sessions you open yourself"
)

// WriteMarket writes the plugin of sessions opened by hand and the
// marketplace's file into the folder of version, and points the marketplace's
// fixed path at that folder.
func WriteMarket(lay layout.Layout, version string) error {
	dir := lay.NestboxDir(version)
	hand := filepath.Join(dir, handPlugin)
	want, err := toolFiles(lay.Bin(), version, handDescription)
	if err != nil {
		return err
	}
	if err := writeFiles(hand, want); err != nil {
		return err
	}
	// Written by an earlier build of the same version.
	if err := os.RemoveAll(filepath.Join(hand, filepath.Dir(hooksPath))); err != nil {
		return err
	}
	p := filepath.Join(dir, ".claude-plugin", "marketplace.json")
	market := marketFile()
	if have, ok, err := fsx.ReadIfExists(p); err != nil || !ok || !bytes.Equal(have, market) {
		if err := fsx.EnsureDir(filepath.Dir(p)); err != nil {
			return err
		}
		if err := fsx.WriteFile(p, market, fileMode); err != nil {
			return err
		}
	}
	link := lay.PluginMarket()
	if now, err := os.Readlink(link); err == nil && now == dir {
		return nil
	}
	// The link is replaced by renaming a new one over it, never removed first.
	var b [8]byte
	_, _ = rand.Read(b[:])
	tmp := fmt.Sprintf("%s.new-%x", link, b) // two writers never share it
	defer os.Remove(tmp)
	if err := os.Symlink(dir, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, link)
}
