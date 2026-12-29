package main

// A backup run and a restore. The work folder's own settings name a memory
// folder inside the run folder, which holds a probe file the run wrote; the
// backup destination is a folder in the run folder. A backup on request
// must copy the probe (and the folders' transcripts, if any), a restore of
// the folder under another path must write the probe's copy there, and the
// probe itself stays as it was. Nothing is restored to its own place.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// probeText is the probe file's content.
func probeText(root string) string {
	return "livecheck probe of the run " + filepath.Base(root) + ": a memory file the backup copies and the restore writes back\n"
}

// backupSteps set the destination, back up and restore.
func (l *live) backupSteps() []step {
	p := l.p
	return []step{
		{name: "set the backup destination", args: []string{"settings", "set", "backup.destination", p.Backup}, terminal: true,
			check: (*live).afterDestination},
		{name: "back up now", args: []string{"backup", "run"}, terminal: true, long: true, check: (*live).afterBackup},
		{name: "restore " + workName + " elsewhere", args: []string{"backup", "restore", "--folder", workName, "--to", p.Restored},
			terminal: true, long: true, check: (*live).afterRestore},
	}
}

// backupState is the part of backup --json --verbose the run reads.
type backupState struct {
	Destination string `json:"destination"`
	Last        *struct {
		Trigger string `json:"trigger"`
		RunDir  string `json:"run_dir"`
		Files   int    `json:"files"`
		Copied  int    `json:"copied"`
		Result  string `json:"result"`
		What    string `json:"what"`
	} `json:"last"`
}

func (l *live) readBackup() (backupState, []string) {
	r, out := l.call(false, "backup", "--json", "--verbose")
	if !ended(r) {
		return backupState{}, out
	}
	var b backupState
	if err := json.Unmarshal([]byte(r.Stdout), &b); err != nil {
		return b, append(out, "backup --json did not read: "+err.Error())
	}
	return b, out
}

// afterDestination: the question was answered and backup names the
// destination.
func (l *live) afterDestination(r Result) []string {
	var out []string
	if r.Answered == 0 {
		out = append(out, "settings set backup.destination asked no question")
	}
	b, p := l.readBackup()
	if out = append(out, p...); p == nil && realPath(b.Destination) != realPath(l.p.Backup) {
		out = append(out, fmt.Sprintf("backup --json gives the destination %q, not %s", b.Destination, l.p.Backup))
	}
	return out
}

// manifestDoc is a backup run's manifest.
type manifestDoc struct {
	Host  string `json:"host"`
	Dir   string `json:"dir"`
	Files []struct {
		Rel    string `json:"rel"`
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
		Run    string `json:"run"`
	} `json:"files"`
}

// afterBackup: the last run is the host's, ended ok with files, and its
// manifest holds the probe.
func (l *live) afterBackup(Result) []string {
	b, out := l.readBackup()
	if out != nil {
		return out
	}
	switch {
	case b.Last == nil:
		return []string{"backup --json gives no last run"}
	case b.Last.Result != "ok":
		return []string{fmt.Sprintf("the last backup's result is %q: %s", b.Last.Result, b.Last.What)}
	case b.Last.Files < 1 || b.Last.RunDir == "":
		return []string{fmt.Sprintf("the last backup holds %d files in %q", b.Last.Files, b.Last.RunDir)}
	}
	l.printf("the backup run %s: %d files, %d copied\n", b.Last.RunDir, b.Last.Files, b.Last.Copied)
	if !strings.HasPrefix(b.Last.RunDir, l.cfg.HostName+"/") {
		out = append(out, fmt.Sprintf("the run folder %s is not under the host's name %s", b.Last.RunDir, l.cfg.HostName))
	}
	m, err := readManifestAt(filepath.Join(l.p.Backup, filepath.FromSlash(b.Last.RunDir), "manifest.json"))
	if err != nil {
		return append(out, "the run's manifest: "+err.Error())
	}
	return append(out, l.manifestProblems(m)...)
}

func readManifestAt(path string) (manifestDoc, error) {
	var m manifestDoc
	b, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

// manifestProblems: the manifest is the host's, holds the probe with its
// SHA-256 and a copy of the same bytes, and holds no login data and nothing
// of the data location.
func (l *live) manifestProblems(m manifestDoc) []string {
	var out []string
	if m.Host != l.cfg.HostName {
		out = append(out, fmt.Sprintf("the manifest's host is %q, not %s", m.Host, l.cfg.HostName))
	}
	probe := []byte(probeText(l.p.Root))
	sum := sha256.Sum256(probe)
	want := hex.EncodeToString(sum[:])
	found := false
	data := realPath(l.p.Data)
	for _, f := range m.Files {
		real := realPath(f.Path)
		if filepath.Base(f.Path) == ".credentials.json" || real == data || within(real, data) {
			out = append(out, "the backup holds "+f.Path)
		}
		if real != realPath(l.p.Probe) {
			continue
		}
		found = true
		l.probeRel = f.Rel
		if f.SHA256 != want {
			out = append(out, fmt.Sprintf("the manifest gives the probe the SHA-256 %s, not %s", f.SHA256, want))
		}
		copyPath := filepath.Join(l.p.Backup, filepath.FromSlash(f.Run), filepath.FromSlash(f.Rel))
		if b, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(b, probe) {
			out = append(out, "the probe's copy "+copyPath+" is missing or differs")
		}
	}
	if !found {
		out = append(out, fmt.Sprintf("the manifest of %d files does not hold the probe %s", len(m.Files), l.p.Probe))
	}
	return out
}

// afterRestore: the question was answered, the probe's copy is written under
// the restore's path with the probe's bytes, the probe itself is unchanged,
// and the change is recorded applied.
func (l *live) afterRestore(r Result) []string {
	var out []string
	if r.Answered == 0 {
		out = append(out, "backup restore asked no question")
	}
	probe := []byte(probeText(l.p.Root))
	if l.probeRel == "" {
		return append(out, "the backup gave no name of the probe, so the restore cannot be checked")
	}
	target := filepath.Join(l.p.Restored, filepath.FromSlash(l.probeRel))
	out = append(out, l.pollFor("the probe is restored to "+target, func() (bool, string) {
		b, err := os.ReadFile(target)
		if err != nil {
			return false, "not there"
		}
		return bytes.Equal(b, probe), fmt.Sprintf("%d bytes, not the probe's", len(b))
	})...)
	if b, err := os.ReadFile(l.p.Probe); err != nil || !bytes.Equal(b, probe) {
		out = append(out, "the probe "+l.p.Probe+" changed or is gone: a restore elsewhere leaves the original")
	}
	res, p := l.call(false, "changes", "--all", "--json")
	if out = append(out, p...); ended(res) {
		d, _ := parseChanges(res.Stdout)
		if !hasApplied(d, "backup_restore") {
			out = append(out, "changes --all --json records no applied restore")
		}
	}
	l.printf("the restore wrote %s\n", target)
	return out
}

func hasApplied(d changesDoc, kind string) bool {
	for _, c := range d.Changes {
		if c.Kind == kind && c.State == "applied" {
			return true
		}
	}
	return false
}
