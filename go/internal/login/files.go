package login

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// backupPrefix starts the name of a login backup in secrets/.
const backupPrefix = "login-backup-"

// credentialsPath is the login file of the config folder the services use;
// on a Mac whose login is in the keychain there is none.
func credentialsPath(l layout.Layout) string { return filepath.Join(l.ConfigDir, ".credentials.json") }

// backup copies the login file to secrets/ before a renewal. It reports the
// backup's path and the file's content, or hadFile false when there is no
// login file to copy (a keychain login, or none).
func backup(creds, secrets string, now time.Time) (path string, data []byte, hadFile bool, err error) {
	data, ok, err := fsx.ReadIfExists(creds)
	if err != nil || !ok {
		return "", nil, false, err
	}
	if err := fsx.EnsureDir(secrets); err != nil {
		return "", nil, true, err
	}
	path = filepath.Join(secrets, backupPrefix+now.UTC().Format("20060102T150405.000000000Z")+".json")
	if err := fsx.WriteFile(path, data, 0o600); err != nil {
		_ = os.Remove(path)
		return "", nil, true, err
	}
	return path, data, true, nil
}

// needsRestore reports whether the old login was overwritten: the login now
// is not one Remote Control takes, or its file is missing or unreadable. A
// file changed to another valid login (a service's refreshed tokens) is left.
func needsRestore(valid bool, creds string) bool {
	if !valid {
		return true
	}
	b, ok, err := fsx.ReadIfExists(creds)
	return err != nil || !ok || !json.Valid(b)
}

// putBack writes the old login file back.
func putBack(creds string, data []byte) error { return fsx.WriteFile(creds, data, 0o600) }

// leftovers lists the backups renewals left in secrets/, oldest first.
func leftovers(secrets string) ([]string, error) {
	entries, err := os.ReadDir(secrets)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), backupPrefix) && !e.IsDir() {
			out = append(out, filepath.Join(secrets, e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// settleResult is what settling the backups a renewal left did.
type settleResult struct {
	found    int
	restored bool
	err      error
}

// settleBackups settles the backups renewals left (a warden that stopped in
// the middle of one): the newest is put back when the old login was
// overwritten, then all are deleted. They stay when putting back fails.
func settleBackups(secrets, creds string, valid bool) settleResult {
	left, err := leftovers(secrets)
	if err != nil || len(left) == 0 {
		return settleResult{err: err}
	}
	r := settleResult{found: len(left)}
	if needsRestore(valid, creds) {
		data, err := os.ReadFile(left[len(left)-1])
		if err == nil {
			err = putBack(creds, data)
		}
		if err != nil {
			r.err = err
			return r
		}
		r.restored = true
	}
	for _, p := range left {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.err = err
		}
	}
	return r
}
