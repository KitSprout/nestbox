package sysservice

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"nestbox/internal/layout"
)

// Names are the system service's names of one install: the launchd labels of
// the keeper's agent and of the boot system service, and the systemd unit.
// The install at the account's default data location has the plain names;
// an install at any other data location carries the place's id in them, so
// two installs of one account never share a name.
type Names struct {
	Keeper string // launchd label of the keeper's agent
	Boot   string // launchd label of the macOS boot system service
	Unit   string // systemd user unit
}

var defaultNames = Names{Keeper: KeeperLabel, Boot: BootLabel, Unit: SystemdUnit}

// idLength is how many hex digits of the place's SHA-256 a name carries.
const idLength = 8

// namesFor works out the names of cfg's install: the default ones at the
// default data location of the account (from the account's home in the user
// database, not $HOME), on Unraid and in the add-on; else the ones with the
// id of the data location's real path.
func namesFor(cfg Config) Names {
	if cfg.Env != layout.MacOS && cfg.Env != layout.Linux {
		return defaultNames
	}
	data := realPath(cfg.Layout.Data)
	if def, err := layout.DefaultData(cfg.Env, cfg.AccountHome); err == nil && realPath(def) == data {
		return defaultNames
	}
	sum := sha256.Sum256([]byte(data))
	id := hex.EncodeToString(sum[:])[:idLength]
	return Names{Keeper: KeeperLabel + "." + id, Boot: BootLabel + "." + id, Unit: "nestbox-" + id + ".service"}
}

// accountHome is the home of the account this process runs as, from the
// user database; $HOME when that cannot be read.
func accountHome() string {
	if u, err := user.Current(); err == nil && filepath.IsAbs(u.HomeDir) {
		return u.HomeDir
	}
	h, _ := os.UserHomeDir()
	return h
}

// realPath is p made absolute and clean with every symbolic link resolved,
// so one place has one spelling (macOS /tmp is /private/tmp). The part that
// does not exist yet is kept as written below the nearest part that does.
func realPath(p string) string {
	p, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	var rest []string
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(append([]string{r}, rest...)...)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(append([]string{p}, rest...)...)
		}
		rest = append([]string{filepath.Base(p)}, rest...)
		p = parent
	}
}

// Names are the system service's names of this install.
func (m *Manager) Names() Names { return m.names }

// Definition is the name of the system service as its manager knows it and
// the file that defines it.
func (m *Manager) Definition() (name, file string) { return m.b.definition() }

// OtherInstall is a system service of this install's name that its manager
// has loaded from another definition file: another nestbox install's.
type OtherInstall struct {
	Name       string // the name found
	Definition string // the definition file the manager reports
}

// OtherInstall asks the system service manager which definition file the
// loaded system service of this install's name came from. It is nil when none
// is loaded, the manager names no file, or the file is this install's own.
func (m *Manager) OtherInstall(ctx context.Context) (*OtherInstall, error) {
	found, err := m.b.loadedFrom(ctx) // first: it may find where the own file is
	name, own := m.b.definition()
	if err != nil || found == "" || realPath(found) == realPath(own) {
		return nil, err
	}
	return &OtherInstall{Name: name, Definition: found}, nil
}

// fieldOf is the value of the first line of out that reads "<key> = value"
// (launchctl print) or "<key>=value" (systemctl show), leading blanks aside.
func fieldOf(out []byte, key string) string {
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		for _, sep := range []string{" = ", "="} {
			if v, ok := strings.CutPrefix(line, key+sep); ok {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}
