package sysservice

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
)

// systemd manages the systemd user service on Linux hosts.
type systemd struct {
	cfg Config
	mu  sync.Mutex
	dir string // the folder of the user's units, once systemd named it
}

func (s *systemd) unit() string { return s.cfg.names.Unit }

// unitPath is where the user's systemd looks for the unit: below its own
// XDG_CONFIG_HOME, which may differ from the one of this process, else below
// ~/.config. A systemd that cannot be asked is asked again the next time.
func (s *systemd) unitPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dir != "" {
		return filepath.Join(s.dir, s.unit())
	}
	ctx, cancel := clock.WithTimeout(context.Background(), clock.Real(), askTimeout)
	defer cancel()
	out, err := s.ctl(ctx, "show-environment")
	base := filepath.Join(s.cfg.Layout.Home, ".config")
	if v := fieldOf(out, "XDG_CONFIG_HOME"); err == nil && filepath.IsAbs(v) {
		base = v
	}
	dir := filepath.Join(base, "systemd", "user")
	if err == nil {
		s.dir = dir
	}
	return filepath.Join(dir, s.unit())
}

// askTimeout is the longest wait for systemd's answer about its environment.
const askTimeout = 10 * time.Second

func (s *systemd) definition() (string, string) { return s.unit(), s.unitPath() }

// loadedFrom reads the FragmentPath systemd reports for the unit, empty when
// it does not have the unit.
func (s *systemd) loadedFrom(ctx context.Context) (string, error) {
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

// unitText is the systemd user service.
func unitText(spec Spec) string {
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=nestbox keeper (keeps a Claude Code Remote Control service for each listed folder)\nAfter=network-online.target\n\n")
	b.WriteString("[Service]\n")
	fmt.Fprintf(&b, "ExecStart=%s keeper\n", unitPercent(strconv.Quote(spec.Exe)))
	fmt.Fprintf(&b, "Restart=always\nRestartSec=5\nTimeoutStopSec=%d\n", SystemdStopTimeoutSeconds)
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
			return fmt.Errorf("systemctl --user %s: %v: %s", strings.Join(args, " "), err, outText(out))
		}
	}
	// Run without a login session too (linger); a refusal is not a failure.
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

func (s *systemd) restart(ctx context.Context) error {
	if out, err := s.ctl(ctx, "restart", s.unit()); err != nil {
		return fmt.Errorf("systemctl --user restart %s: %v: %s", s.unit(), err, outText(out))
	}
	return nil
}

// restartApart only queues the restart, and is not waited for: systemd
// ends the unit's whole control group, a caller inside it included, and the
// stop can reach a waiting caller before systemctl's exit does.
func (s *systemd) restartApart(ctx context.Context) error {
	if out, err := s.cfg.Apart(ctx, "systemctl", "--user", "restart", "--no-block", s.unit()); err != nil {
		return fmt.Errorf("systemctl --user restart --no-block %s: %v: %s", s.unit(), err, outText(out))
	}
	return nil
}

// reload tells systemd about the put-back unit and enables it, without
// starting or restarting it.
func (s *systemd) reload(ctx context.Context) error {
	for _, args := range [][]string{{"daemon-reload"}, {"enable", s.unit()}} {
		if out, err := s.ctl(ctx, args...); err != nil {
			return fmt.Errorf("systemctl --user %s: %v: %s", strings.Join(args, " "), err, outText(out))
		}
	}
	return nil
}

func (s *systemd) remove(ctx context.Context) error {
	_, _ = s.ctl(ctx, "disable", "--now", s.unit())
	if err := os.Remove(s.unitPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	_, _ = s.ctl(ctx, "daemon-reload")
	return nil
}

func (s *systemd) bootService() bootService { return nil }
