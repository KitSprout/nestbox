package sysservice

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
)

// s6 manages the keeper as the s6-overlay longrun of the Home Assistant
// add-on. The add-on image ships the longrun; its run script starts nothing
// until install has written the keeper file, then sources that file and execs
// the keeper. The file lives in the data location, under the add-on's /data,
// so a rebuilt container starts the keeper again by itself. The longrun's own
// definition belongs to the add-on package and is not checked.
type s6 struct{ cfg Config }

func (s *s6) path() string { return s.cfg.Layout.S6KeeperEnv() }

// s6KeeperFile is the POSIX sh fragment the run script sources: the keeper's
// environment exported, and its executable named.
func s6KeeperFile(spec Spec) string {
	var b strings.Builder
	b.WriteString("# Written by nestbox install; read by the add-on's s6 run script. Do not edit.\n")
	for _, k := range sortedKeys(spec.Env) {
		fmt.Fprintf(&b, "export %s=%s\n", k, shQuote(spec.Env[k]))
	}
	fmt.Fprintf(&b, "NESTBOX_KEEPER_EXE=%s\n", shQuote(spec.Exe))
	return b.String()
}

func (s *s6) files(spec Spec) []File {
	return []File{{Path: s.path(), Content: []byte(s6KeeperFile(spec)), Restorable: true, Mode: 0o600}}
}

func (s *s6) install(ctx context.Context, spec Spec) error {
	if err := checkEnv(spec.Env); err != nil {
		return err
	}
	if err := fsx.EnsureDir(s.cfg.Layout.Logs()); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path()), 0o700); err != nil {
		return err
	}
	if err := fsx.WriteFile(s.path(), []byte(s6KeeperFile(spec)), 0o600); err != nil {
		return err
	}
	return s.start(ctx)
}

// running reports whether s6 has the longrun up and wanted up.
func (s *s6) running(ctx context.Context) (bool, error) {
	out, err := s.cfg.Run(ctx, "s6-svstat", "-o", "up,wantedup", s.cfg.S6Dir)
	if err != nil {
		if exitedNonZero(err) {
			return false, nil
		}
		return false, err
	}
	return strings.Join(strings.Fields(string(out)), " ") == "true true", nil
}

func (s *s6) restart(ctx context.Context) error { return s.svc(ctx, "-r") }
func (s *s6) stop(ctx context.Context) error    { return s.svc(ctx, "-d") }
func (s *s6) start(ctx context.Context) error   { return s.svc(ctx, "-u") }

// svc sends the longrun one of s6-svc's requests.
func (s *s6) svc(ctx context.Context, request string) error {
	if out, err := s.cfg.Run(ctx, "s6-svc", request, s.cfg.S6Dir); err != nil {
		return fmt.Errorf("s6-svc %s %s: %v: %s", request, s.cfg.S6Dir, err, outText(out))
	}
	return nil
}

// restartApart is the restart: s6-svc only signals the supervisor.
func (s *s6) restartApart(ctx context.Context) error { return s.restart(ctx) }

// reload has nothing to do: the run script reads the file when it starts.
func (s *s6) reload(context.Context, bool) error { return nil }

func (s *s6) remove(ctx context.Context) error {
	_, _ = s.cfg.Run(ctx, "s6-svc", "-d", s.cfg.S6Dir)
	if err := os.Remove(s.path()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *s6) bootService() bootService { return nil }

func (s *s6) definition() (string, string) { return filepath.Base(s.cfg.S6Dir), s.path() }

// loadedFrom: one container holds one install.
func (s *s6) loadedFrom(context.Context) (string, error) { return "", nil }

func (s *s6) bootTodo() string { return "" }
