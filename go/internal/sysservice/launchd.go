package sysservice

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"nestbox/internal/fsx"
)

// noDomain is launchctl bootstrap's exit status when the domain does not
// support the action.
const noDomain = 125

// launchd manages the LaunchAgent loaded into the user's background domain.
type launchd struct{ cfg Config }

func (s *launchd) agentPath() string {
	return filepath.Join(s.cfg.Layout.Home, "Library", "LaunchAgents", s.cfg.names.Keeper+".plist")
}

func (s *launchd) daemonPath() string {
	return filepath.Join(s.cfg.SystemDir, s.cfg.names.Boot+".plist")
}
func (s *launchd) domain() string { return "user/" + strconv.Itoa(s.cfg.UID) }
func (s *launchd) target() string { return s.domain() + "/" + s.cfg.names.Keeper }

func (s *launchd) definition() (string, string) { return s.cfg.names.Keeper, s.agentPath() }

// loadedFrom reads the path = line of launchctl print.
func (s *launchd) loadedFrom(ctx context.Context) (string, error) {
	out, err := s.cfg.Run(ctx, "launchctl", "print", s.target())
	if err != nil {
		if exitedNonZero(err) {
			return "", nil
		}
		return "", err
	}
	return fieldOf(out, "path"), nil
}

func (s *launchd) files(spec Spec) []File {
	return []File{
		{Path: s.agentPath(), Content: []byte(agentPlist(s.cfg, spec)), Restorable: true},
		{Path: s.daemonPath(), Content: []byte(daemonPlist(s.cfg.names.Boot, s.domain(), s.agentPath()))},
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

const plistHead = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`

// agentPlist is the LaunchAgent: a user-level service in the background
// domain, restarted when it ends, loaded without a desktop login.
func agentPlist(cfg Config, spec Spec) string {
	var b strings.Builder
	b.WriteString(plistHead)
	kv := func(k, v string) { fmt.Fprintf(&b, "\t<key>%s</key>\n\t<string>%s</string>\n", k, xmlEscape(v)) }
	kv("Label", cfg.names.Keeper)
	fmt.Fprintf(&b, "\t<key>ProgramArguments</key>\n\t<array>\n\t\t<string>%s</string>\n\t\t<string>keeper</string>\n\t</array>\n", xmlEscape(spec.Exe))
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<true/>\n")
	fmt.Fprintf(&b, "\t<key>ExitTimeOut</key>\n\t<integer>%d</integer>\n", LaunchdExitTimeoutSeconds)
	// Only the background domain loads without a desktop login.
	kv("LimitLoadToSessionType", "Background")
	if len(spec.Env) > 0 {
		b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
		for _, k := range sortedKeys(spec.Env) {
			fmt.Fprintf(&b, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", xmlEscape(k), xmlEscape(spec.Env[k]))
		}
		b.WriteString("\t</dict>\n")
	}
	kv("StandardOutPath", cfg.Layout.KeeperLog())
	kv("StandardErrorPath", cfg.Layout.KeeperLog())
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

// daemonPlist is the boot system service: at boot it bootstraps the user's keeper
// LaunchAgent into the user's background domain, and does nothing else.
func daemonPlist(label, domain, agentPath string) string {
	var b strings.Builder
	b.WriteString(plistHead)
	fmt.Fprintf(&b, "\t<key>Label</key>\n\t<string>%s</string>\n", xmlEscape(label))
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range []string{"/bin/launchctl", "bootstrap", domain, agentPath} {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", xmlEscape(a))
	}
	b.WriteString("\t</array>\n\t<key>RunAtLoad</key>\n\t<true/>\n</dict>\n</plist>\n")
	return b.String()
}

func (s *launchd) install(ctx context.Context, spec Spec) error {
	if err := fsx.EnsureDir(s.cfg.Layout.Logs()); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.agentPath()), 0o755); err != nil {
		return err
	}
	if err := fsx.WriteFile(s.agentPath(), []byte(agentPlist(s.cfg, spec)), 0o644); err != nil {
		return err
	}
	return s.load(ctx)
}

func (s *launchd) loaded(ctx context.Context) (bool, error) {
	_, err := s.cfg.Run(ctx, "launchctl", "print", s.target())
	if err == nil {
		return true, nil
	}
	if exitedNonZero(err) {
		return false, nil
	}
	return false, err
}

// load bootstraps the LaunchAgent. A failure while launchd has the service
// after all (as when it was loaded already) is no failure.
func (s *launchd) load(ctx context.Context) error {
	out, err := s.cfg.Run(ctx, "launchctl", "bootstrap", s.domain(), s.agentPath())
	if err == nil {
		return nil
	}
	if ok, lerr := s.loaded(ctx); lerr == nil && ok {
		return nil
	}
	text := outText(out)
	var ee *ExitError
	if (asExit(err, &ee) && ee.Code == noDomain) || strings.Contains(text, "Domain does not support specified action") {
		return fmt.Errorf("loading the startup entry failed: launchd does not accept the background domain %s; "+
			"the settings are already written; run install again once the problem is solved. launchctl said: %s", s.domain(), text)
	}
	return failed("launchctl bootstrap", out, err)
}

func (s *launchd) running(ctx context.Context) (bool, error) { return s.loaded(ctx) }

func (s *launchd) holds(ctx context.Context) (bool, error) { return s.loaded(ctx) }

// unregister has nothing to do: without its definition the agent is not loaded again.
func (s *launchd) unregister(context.Context) error { return nil }

func (s *launchd) restart(ctx context.Context) error {
	if out, err := s.cfg.Run(ctx, "launchctl", "kickstart", "-k", s.target()); err != nil {
		return failed("launchctl kickstart", out, err)
	}
	return nil
}

// restartApart starts the kickstart in a session of its own and does not
// wait for it: the keeper's stop ends the caller before kickstart returns.
func (s *launchd) restartApart(ctx context.Context) error {
	if out, err := s.cfg.Apart(ctx, "launchctl", "kickstart", "-k", s.target()); err != nil {
		return failed("launchctl kickstart", out, err)
	}
	return nil
}

func (s *launchd) reload(ctx context.Context, _ bool) error {
	// The loaded service keeps running from launchd's memory, so only a
	// service that is not loaded needs bootstrapping; bootout would end the
	// keeper and the warden that is calling.
	if ok, err := s.loaded(ctx); err != nil || ok {
		return err
	}
	return s.load(ctx)
}

// remove boots the service out and deletes its definition. launchd keeps the
// service, still printed as loaded, while the keeper stops its services
// (up to ExitTimeOut): bootout returns before that, at once or with
// "Operation now in progress". The caller waits for the end.
func (s *launchd) remove(ctx context.Context) error {
	if err := s.stop(ctx); err != nil {
		return err
	}
	if err := os.Remove(s.agentPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *launchd) stop(ctx context.Context) error {
	out, err := s.cfg.Run(ctx, "launchctl", "bootout", s.target())
	if err != nil && !strings.Contains(string(out), "No such process") && !strings.Contains(string(out), "Could not find") &&
		!strings.Contains(string(out), "Operation now in progress") {
		return failed("launchctl bootout", out, err)
	}
	return nil
}

func (s *launchd) start(ctx context.Context) error { return s.load(ctx) }

func (s *launchd) bootService() bootService { return boot{s} }

// boot is the LaunchDaemon, installed and removed with sudo.
type boot struct{ s *launchd }

func (b boot) install(ctx context.Context, spec Spec) error {
	s := b.s
	if err := fsx.EnsureDir(s.cfg.Layout.Tmp()); err != nil {
		return err
	}
	staged := filepath.Join(s.cfg.Layout.Tmp(), s.cfg.names.Boot+".plist")
	if err := fsx.WriteFile(staged, []byte(daemonPlist(s.cfg.names.Boot, s.domain(), s.agentPath())), 0o644); err != nil {
		return err
	}
	defer os.Remove(staged)
	for _, a := range [][]string{
		{"sudo", "/usr/bin/install", "-m", "644", "-o", "root", "-g", "wheel", staged, s.daemonPath()},
		{"sudo", "launchctl", "bootstrap", "system", s.daemonPath()},
	} {
		if _, err := s.cfg.RunTTY(ctx, a[0], a[1:]...); err != nil {
			if a[1] == "launchctl" && exitedNonZero(err) {
				continue // already loaded, or cut off: its file is in place, so it runs at the next boot anyway
			}
			return fmt.Errorf("installing the boot system service: %s: %v", strings.Join(a[1:], " "), err)
		}
	}
	return nil
}

func (b boot) remove(ctx context.Context) error {
	s := b.s
	if _, err := os.Stat(s.daemonPath()); os.IsNotExist(err) {
		return nil
	}
	_, _ = s.cfg.RunTTY(ctx, "sudo", "launchctl", "bootout", "system/"+s.cfg.names.Boot)
	if _, err := s.cfg.RunTTY(ctx, "sudo", "rm", "-f", s.daemonPath()); err != nil {
		return fmt.Errorf("removing the boot system service: %v", err)
	}
	return nil
}

func (s *launchd) bootTodo() string { return "" }
