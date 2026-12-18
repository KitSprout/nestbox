package claudedist

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// Platform names this host the way manifests do: darwin-arm64,
// darwin-x64, linux-arm64, linux-x64, and linux-*-musl on musl systems (the
// Home Assistant container).
func Platform() (string, error) { return platformFor(runtime.GOOS, runtime.GOARCH, "/") }

func platformFor(goos, goarch, root string) (string, error) {
	var arch, libcArch string
	switch goarch {
	case "arm64":
		arch, libcArch = "arm64", "aarch64"
	case "amd64":
		arch, libcArch = "x64", "x86_64"
	default:
		return "", fmt.Errorf("architecture %s is not supported", goarch)
	}
	switch goos {
	case "darwin":
		return "darwin-" + arch, nil
	case "linux":
		if musl(root, libcArch) {
			return "linux-" + arch + "-musl", nil
		}
		return "linux-" + arch, nil
	}
	return "", fmt.Errorf("platform %s is not supported", goos)
}

// musl reports whether root's C library is musl: Alpine's
// lib/libc.musl-<arch>.so.1 (what the official install script checks), or a
// musl loader with no glibc loader beside it (a glibc system can have the
// musl package installed).
func musl(root, libcArch string) bool {
	if _, err := os.Stat(filepath.Join(root, "lib", "libc.musl-"+libcArch+".so.1")); err == nil {
		return true
	}
	if m, _ := filepath.Glob(filepath.Join(root, "lib", "ld-musl-*")); len(m) == 0 {
		return false
	}
	for _, pat := range []string{"lib/ld-linux-*", "lib64/ld-linux-*", "lib/*-linux-gnu/ld-linux-*",
		"usr/lib/ld-linux-*", "usr/lib64/ld-linux-*"} {
		if m, _ := filepath.Glob(filepath.Join(root, pat)); len(m) > 0 {
			return false
		}
	}
	return true
}
