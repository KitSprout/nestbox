package releases

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// InfoAsset is the name of the file in which a release says what it needs and
// what it holds.
const InfoAsset = "release.json"

// Info is a release's release.json. Every version reads it, so it only
// grows: a field this version does not know is passed over.
type Info struct {
	Schema  int    `json:"schema"`
	Version string `json:"version"`
	// MinimumCompatible is the version from which a host comes to this
	// release with its services running and its data as it is.
	MinimumCompatible string `json:"minimum_compatible"`
	// ConvertsFrom is the oldest version whose data the release converts.
	ConvertsFrom string `json:"converts_from"`
	// Reads gives, by the name of a stored format, the highest form of it that
	// the release reads.
	Reads map[string]int `json:"reads"`
	// Files names the executable by <os>-<arch>.
	Files map[string]string `json:"files"`
	// ClaudeMinimum is the lowest Claude Code the release starts services
	// with; "" when it does not say.
	ClaudeMinimum string `json:"claude_minimum,omitempty"`
}

// The oldest version that comes to this one with its services running, and the
// oldest whose data this one converts; and the stored formats with the highest
// form this version reads. The formats are declared beside what is stored,
// where the release tool does not reach: a test of the program holds the last
// two equal to those declarations.
const (
	minimumCompatible = "0.5.0"
	convertsFrom      = "0.4.1"
)

var reads = map[string]int{"database": 2, "settings": 2, "switch": 1, "backup_set": 1, "spool": 1, "session_backup": 1}

// Platforms are the platforms a release has an executable for.
var Platforms = []string{"darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"}

// Declared is the release.json of this program published as version;
// claudeMinimum is the lowest Claude Code it runs.
func Declared(version, claudeMinimum string) Info {
	i := Info{Schema: 1, Version: version, MinimumCompatible: minimumCompatible, ConvertsFrom: convertsFrom,
		Reads: map[string]int{}, Files: map[string]string{}, ClaudeMinimum: claudeMinimum}
	for name, form := range reads {
		i.Reads[name] = form
	}
	for _, p := range Platforms {
		i.Files[p] = AssetName(version, p)
	}
	return i
}

// AssetName is the name of version's executable for a platform (<os>-<arch>).
// Only a release is made by it: who fetches one takes the name from its
// release.json.
func AssetName(version, platform string) string {
	return "nestbox_" + version + "_" + strings.ReplaceAll(platform, "-", "_")
}

// FormerAsset is the name of the executable for a platform (<os>-<arch>) in a
// release before 0.5.0. Nestbox 0.4.0 finds it by this name alone, and so does
// a repair in a release without a release.json.
func FormerAsset(platform string) string { return "nestbox-" + platform }

// ParseInfo reads the release.json of the release version and checks what it
// states.
func ParseInfo(b []byte, version string) (Info, error) {
	if len(b) > capInfo {
		return Info{}, fmt.Errorf("%s is over its cap of %d bytes", InfoAsset, capInfo)
	}
	var i Info
	if err := json.Unmarshal(b, &i); err != nil {
		return Info{}, fmt.Errorf("%s: %w", InfoAsset, err)
	}
	if i.Schema != 1 {
		return Info{}, fmt.Errorf("%s has the schema %d, not 1", InfoAsset, i.Schema)
	}
	if i.Version != version {
		return Info{}, fmt.Errorf("%s is of version %q, not %s", InfoAsset, i.Version, version)
	}
	for name, v := range map[string]string{"minimum_compatible": i.MinimumCompatible, "converts_from": i.ConvertsFrom} {
		if !ValidVersion(v) {
			return Info{}, fmt.Errorf("%s gives %s as %q, not a version", InfoAsset, name, v)
		}
	}
	if i.ClaudeMinimum != "" && !ValidVersion(i.ClaudeMinimum) {
		return Info{}, fmt.Errorf("%s gives claude_minimum as %q, not a version", InfoAsset, i.ClaudeMinimum)
	}
	if len(i.Files) == 0 || len(i.Reads) == 0 {
		return Info{}, errors.New(InfoAsset + " names no files or no formats")
	}
	for p, f := range i.Files {
		if f == "" || filepath.Base(f) != f || strings.ContainsAny(f, `/\?#%`) || f == "." || f == ".." {
			return Info{}, fmt.Errorf("%s names %q for %s, not a file of the release", InfoAsset, f, p)
		}
	}
	return i, nil
}
