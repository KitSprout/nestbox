// Package repair decides the repair of a missing or damaged Claude Code
// executable. Nothing is kept between checks: each check reads the files
// (the executable, the SHA-256 recorded at download, the hard link) and Next
// names the step to take, in order: restore the permissions when the content
// matches, restore from the hard link when its content matches, download the
// same version again, use another version. Pick chooses that other version.
package repair

import (
	"slices"

	"nestbox/internal/claudecli"
	"nestbox/internal/versions/items"
)

// Files is what a check found of one version's executable.
type Files struct {
	Version    string
	Exists     bool // the path exists
	Regular    bool // and is a regular file
	Executable bool // with its execute bits
	// Hashed says SHA holds the file's SHA-256; a check hashes only when
	// the file checks fail or damage is suspected.
	Hashed bool
	SHA    string
	// Recorded is the SHA-256 recorded at download; "" when none is.
	Recorded string
	// LinkSHA is the hard link's SHA-256; "" when there is no link.
	LinkSHA string
	// DownloadFailed says the same version could not be downloaded again
	// since the last sound check.
	DownloadFailed bool
}

// Step is the next thing to do for an executable.
type Step string

const (
	Fine        Step = "fine"        // nothing to repair
	Hash        Step = "hash"        // check again, hashing the content
	Permissions Step = "permissions" // the content matches: restore the execute bits
	Link        Step = "link"        // put the hard link's content back
	Download    Step = "download"    // download the same version again
	Another     Step = "another"     // move the services to another version
)

// Next names the step for what a check found.
func Next(f Files) Step {
	content := f.Recorded == "" || (f.Hashed && f.SHA == f.Recorded)
	switch {
	case f.Exists && f.Regular && f.Executable && (!f.Hashed || content):
		return Fine
	case f.Exists && f.Regular && !f.Hashed && f.Recorded != "":
		return Hash
	case f.Exists && f.Regular && content:
		return Permissions
	case f.Recorded != "" && f.LinkSHA == f.Recorded:
		return Link
	case !f.DownloadFailed:
		return Download
	}
	return Another
}

// Candidate is a version on the host that a repair may move services to.
type Candidate struct {
	Version string
	State   string // its state; a bad or refused one is never used
	RanHere bool   // a service ran it on this host
	Sound   bool   // its executable checked sound
}

// Pick chooses the version to move the services of broken to: the newest
// sound version that ran here; with none, in auto mode (off false), the
// newest sound verified one that never ran. A version below the lowest
// nestbox runs is never chosen.
func Pick(cands []Candidate, broken string, off bool) (string, bool) {
	var ran, fresh []string
	for _, c := range cands {
		if c.Version == broken || !c.Sound || c.State == items.Bad || c.State == items.Refused {
			continue
		}
		if v, err := claudecli.ParseVersion(c.Version); err == nil && v.Less(claudecli.MinVersion) {
			continue
		}
		switch {
		case c.RanHere:
			ran = append(ran, c.Version)
		case c.State == items.Verified:
			fresh = append(fresh, c.Version)
		}
	}
	if v, ok := newest(ran); ok {
		return v, true
	}
	if off {
		return "", false
	}
	return newest(fresh)
}

func newest(vs []string) (string, bool) {
	if len(vs) == 0 {
		return "", false
	}
	return slices.MaxFunc(vs, func(a, b string) int {
		va, _ := claudecli.ParseVersion(a)
		vb, _ := claudecli.ParseVersion(b)
		switch {
		case va.Less(vb):
			return -1
		case vb.Less(va):
			return 1
		}
		return 0
	}), true
}
