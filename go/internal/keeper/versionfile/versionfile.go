// Package versionfile checks the executable of a version before the keeper starts
// it as a warden or puts it in its own place. A failed check has its code of
// package ipc.
package versionfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// CheckPath is the first half of the upgrade checks of a new version's
// executable, for upgrade_warden and upgrade_keeper: the version is one path
// element and exe is exactly <data>/versions/nestbox/<version>/nestbox.
func CheckPath(lay layout.Layout, exe, version string) error {
	if version == "" || version == "." || version == ".." || strings.ContainsAny(version, "/\x00") {
		return logx.Code(fmt.Errorf("version %q is not one path element", version), ipc.CodeNotVersionPath)
	}
	want := lay.NestboxExe(version)
	if !filepath.IsAbs(exe) || exe != want {
		return logx.Code(fmt.Errorf("exe %q is not %s", exe, want), ipc.CodeNotVersionPath)
	}
	return nil
}

// Check is the second half: exe, resolved, stays inside its
// version's folder and passes CheckFile. It returns exe resolved.
func Check(lay layout.Layout, exe, version string) (string, error) {
	res, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", logx.Code(err, ipc.CodeMissing)
	}
	// The version folder is taken under versions/nestbox resolved, not
	// resolved itself: a version folder that is a link elsewhere does not
	// count (the data location itself may be under one: /tmp on macOS).
	dir := lay.NestboxDir(version)
	root, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil {
		return "", logx.Code(err, ipc.CodeMissing)
	}
	if !strings.HasPrefix(res, filepath.Join(root, version)+string(filepath.Separator)) {
		return "", logx.Code(fmt.Errorf("%s resolves to %s, outside %s", exe, res, dir), ipc.CodeOutsideVersion)
	}
	if err := CheckFile(res, os.Getuid()); err != nil {
		return "", err
	}
	return res, nil
}

// CheckFile says whether path may be started as a warden or a keeper
// (the upgrade's file checks): after resolving links a regular file,
// executable by its owner, owned by uid (the keeper's) and writable by no one
// else. The error carries the failed check as its reason code.
func CheckFile(path string, uid int) error {
	fi, err := os.Stat(path)
	if err != nil {
		return logx.Code(err, ipc.CodeMissing)
	}
	if !fi.Mode().IsRegular() {
		return logx.Code(fmt.Errorf("%s is not a regular file", path), ipc.CodeNotRegular)
	}
	perm := fi.Mode().Perm()
	if perm&0o100 == 0 {
		return logx.Code(fmt.Errorf("%s is not executable (%v)", path, perm), ipc.CodeNotExecutable)
	}
	if perm&0o022 != 0 {
		return logx.Code(fmt.Errorf("%s is writable by group or others (%v)", path, perm), ipc.CodeWritable)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != uid {
		return logx.Code(fmt.Errorf("%s is not owned by uid %d", path, uid), ipc.CodeNotOwner)
	}
	return nil
}
