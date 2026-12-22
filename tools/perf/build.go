package main

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var releaseTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// newestTag is the release tag of the highest version, "" without any.
func newestTag(tags []string) string {
	best, bestOf := "", [3]int{-1}
	for _, t := range tags {
		m := releaseTag.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		var v [3]int
		for i := range v {
			v[i], _ = strconv.Atoi(m[i+1])
		}
		for i := range v {
			if v[i] != bestOf[i] {
				if v[i] > bestOf[i] {
					best, bestOf = t, v
				}
				break
			}
		}
	}
	return best
}

func git(repo string, args ...string) (string, error) {
	out, err := output(repo, "git", args...)
	return strings.TrimSpace(string(out)), err
}

func output(dir, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, errOut.Bytes())
	}
	return out, nil
}

// extract writes the files of a commit into dir. The repository itself gets
// no worktree, so nothing is left in it however the run ends.
func extract(repo, ref, dir string) error {
	b, err := output(repo, "git", "archive", "--format=tar", ref)
	if err != nil {
		return err
	}
	r := tar.NewReader(bytes.NewReader(b))
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o755)
		case tar.TypeReg:
			if err = root.MkdirAll(filepath.Dir(name), 0o755); err == nil {
				var f *os.File
				if f, err = root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode).Perm()); err == nil {
					_, err = io.Copy(f, r)
					err = errors.Join(err, f.Close())
				}
			}
		}
		if err != nil {
			return fmt.Errorf("%s of %s: %w", name, ref, err)
		}
	}
}

// compile builds the program of the Go module in src as a release is built,
// but for the switch that lets the isolated hosts be steered.
func compile(src, exe string) error {
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false",
		"-ldflags", "-s -w -X nestbox/internal/app.testBuild=1", "-o", exe, ".")
	cmd.Dir = src
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("building %s: %w\n%s", src, err, out)
	}
	return nil
}

// place copies an executable into a folder of its own. Every side gets a
// copy: a file as the linker wrote it starts measurably slower than its copy.
func place(exe, dir string) (string, error) {
	b, err := os.ReadFile(exe)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, "nestbox")
	return dst, os.WriteFile(dst, b, 0o755)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
