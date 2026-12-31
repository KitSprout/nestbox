package sysservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"nestbox/internal/fsx"
	"nestbox/internal/pattern"
)

// systemd manages the systemd user service on Linux hosts.
type systemd struct {
	cfg Config
	mu  sync.Mutex
	dir string // the folder of the user's own units, once systemd named it
}

func (s *systemd) unit() string { return s.cfg.names.Unit }

// unitPath is where the user's systemd looks for the unit, as locate found it;
// ~/.config until then. It runs nothing: the warden's loop asks for it.
func (s *systemd) unitPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.dir
	if dir == "" {
		dir = filepath.Join(s.cfg.Layout.Home, ".config", "systemd", "user")
	}
	return filepath.Join(dir, s.unit())
}

// locate asks the user's systemd for the folder of the user's own units: below
// the XDG_CONFIG_HOME systemd itself was started with, which neither this
// process nor the environment systemd gives to services has to have.
func (s *systemd) locate(ctx context.Context) {
	s.mu.Lock()
	known := s.dir != ""
	s.mu.Unlock()
	if known {
		return
	}
	out, err := s.ctl(ctx, "show", "-p", "UnitPath")
	if err != nil {
		return // asked again the next time
	}
	for _, dir := range strings.Fields(fieldOf(out, "UnitPath")) {
		// The folders for every user of the host come after the user's own. They
		// are met first where that has a space in its path, which this list cannot
		// hold.
		if strings.HasPrefix(dir, "/etc/") {
			return
		}
		if filepath.IsAbs(dir) && strings.HasSuffix(dir, "/systemd/user") {
			s.mu.Lock()
			s.dir = dir
			s.mu.Unlock()
			return
		}
	}
}

func (s *systemd) definition() (string, string) { return s.unit(), s.unitPath() }

// reachable asks the user's systemd for something it always answers. A host that was
// not started by systemd has none to reach.
func (s *systemd) reachable(ctx context.Context) error {
	if _, err := os.Stat(s.cfg.SystemdDir); err != nil {
		return nil
	}
	_, err := s.ctl(ctx, "show", "-p", "Version")
	if e := (*ExitError)(nil); errors.As(err, &e) && outText(e.Out) != "" {
		return errors.New(outText(e.Out)) // systemd's own words
	}
	return err
}

// loadedFrom reads the FragmentPath systemd reports for the unit, empty when
// it does not have the unit.
func (s *systemd) loadedFrom(ctx context.Context) (string, error) {
	s.locate(ctx)
	out, err := s.ctl(ctx, "show", "-p", "FragmentPath", s.unit())
	if err != nil {
		if exitedNonZero(err) {
			return "", nil
		}
		return "", err
	}
	return fieldOf(out, "FragmentPath"), nil
}

func (s *systemd) files(spec Spec) []File {
	return []File{{Path: s.unitPath(), Content: []byte(unitText(spec)), Restorable: true}}
}

// unitText is the systemd user service. A process of a session that runs out of
// memory ends alone (OOMPolicy), or systemd would stop every folder; the keeper
// is told to stop first and ends its services itself (KillMode); restarts that
// follow one another are not counted (StartLimitIntervalSec), as systemd would
// give up after five.
func unitText(spec Spec) string {
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=nestbox keeper (keeps a Claude Code Remote Control service for each listed folder)\nAfter=network-online.target\nStartLimitIntervalSec=0\n\n")
	b.WriteString("[Service]\n")
	fmt.Fprintf(&b, "ExecStart=%s keeper\n", unitPercent(strconv.Quote(spec.Exe)))
	fmt.Fprintf(&b, "Restart=always\nRestartSec=5\nTimeoutStopSec=%d\nKillMode=mixed\nOOMPolicy=continue\n", SystemdStopTimeoutSeconds)
	for _, k := range sortedKeys(spec.Env) {
		fmt.Fprintf(&b, "Environment=%s\n", unitPercent(strconv.Quote(k+"="+spec.Env[k])))
	}
	b.WriteString("\n[Install]\nWantedBy=default.target\n")
	return b.String()
}

// unitPercent writes each % as %%: in ExecStart and Environment a % starts a
// systemd specifier.
func unitPercent(s string) string { return strings.ReplaceAll(s, "%", "%%") }

func (s *systemd) ctl(ctx context.Context, args ...string) ([]byte, error) {
	return s.cfg.Run(ctx, "systemctl", append([]string{"--user"}, args...)...)
}

func (s *systemd) install(ctx context.Context, spec Spec) error {
	s.locate(ctx)
	if err := fsx.EnsureDir(s.cfg.Layout.Logs()); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.unitPath()), 0o755); err != nil {
		return err
	}
	if err := fsx.WriteFile(s.unitPath(), []byte(unitText(spec)), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", s.unit()}} {
		if out, err := s.ctl(ctx, args...); err != nil {
			return failed("systemctl --user "+strings.Join(args, " "), out, err)
		}
	}
	// Run without a login session too (linger); a refusal is not a failure, and
	// bootTodo says what is left to do.
	if spec.User != "" {
		_, _ = s.cfg.Run(ctx, "loginctl", "enable-linger", spec.User)
	}
	return nil
}

// running reports whether the unit is both enabled and active.
func (s *systemd) running(ctx context.Context) (bool, error) {
	for _, q := range []string{"is-enabled", "is-active"} {
		if _, err := s.ctl(ctx, q, "--quiet", s.unit()); err != nil {
			if exitedNonZero(err) {
				return false, nil
			}
			return false, err
		}
	}
	return true, nil
}

// unitState is a state as is-enabled prints it, which an error is not.
var unitState = pattern.Late(`^[a-z-]+$`)

// enabled asks systemd whether the unit starts with the account's services.
func (s *systemd) enabled(ctx context.Context) (bool, error) {
	out, err := s.ctl(ctx, "is-enabled", s.unit())
	if exitedNonZero(err) && unitState().MatchString(outText(out)) {
		return false, nil
	}
	return err == nil, err
}

func (s *systemd) holds(ctx context.Context) (bool, error) {
	_, err := s.ctl(ctx, "is-active", "--quiet", s.unit())
	if exitedNonZero(err) {
		return false, nil
	}
	return err == nil, err
}

func (s *systemd) unregister(ctx context.Context) error { return s.unitDo(ctx, "disable") }

func (s *systemd) restart(ctx context.Context) error {
	return s.unitDo(ctx, "restart")
}

func (s *systemd) stop(ctx context.Context) error  { return s.unitDo(ctx, "stop") }
func (s *systemd) start(ctx context.Context) error { return s.unitDo(ctx, "start") }

func (s *systemd) unitDo(ctx context.Context, verb string) error {
	if out, err := s.ctl(ctx, verb, s.unit()); err != nil {
		return failed("systemctl --user "+verb+" "+s.unit(), out, err)
	}
	return nil
}

// restartApart only queues the restart, and is not waited for: systemd
// ends the unit's whole control group, a caller inside it included, and the
// stop can reach a waiting caller before systemctl's exit does.
func (s *systemd) restartApart(ctx context.Context) error {
	if out, err := s.cfg.Apart(ctx, "systemctl", "--user", "restart", "--no-block", s.unit()); err != nil {
		return failed("systemctl --user restart --no-block "+s.unit(), out, err)
	}
	return nil
}

// reload tells systemd about the written unit, and enables one that was put
// back, without starting or restarting it.
func (s *systemd) reload(ctx context.Context, back bool) error {
	calls := [][]string{{"daemon-reload"}}
	if back {
		calls = append(calls, []string{"enable", s.unit()})
	}
	for _, args := range calls {
		if out, err := s.ctl(ctx, args...); err != nil {
			return failed("systemctl --user "+strings.Join(args, " "), out, err)
		}
	}
	return nil
}

func (s *systemd) remove(ctx context.Context) error {
	s.locate(ctx)
	_, _ = s.ctl(ctx, "disable", "--now", s.unit())
	if err := os.Remove(s.unitPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	_, _ = s.ctl(ctx, "daemon-reload")
	return nil
}

func (s *systemd) bootService() bootService { return nil }

// bootTodo: without lingering the user's systemd ends with the last login and
// does not start with the host.
func (s *systemd) bootTodo() string {
	// The file is named as the account, a backslash (of a domain) escaped.
	if _, err := os.Stat(filepath.Join(s.cfg.LingerDir, strings.ReplaceAll(s.cfg.User, `\`, `\\`))); err == nil {
		return ""
	}
	return "sudo loginctl enable-linger " + s.cfg.User
}
