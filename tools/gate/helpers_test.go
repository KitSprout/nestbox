package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fixture writes files (path relative to a new repository root -> content)
// and returns an env over it, with the program module in go/ and an empty
// gate module folder.
func fixture(t *testing.T, files map[string]string) *env {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"go", filepath.Join("tools", "gate")} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &env{root: root, goDir: filepath.Join(root, "go"), gateDir: filepath.Join(root, "tools", "gate"), budgets: true, partial: true, out: &bytes.Buffer{}}
}

const fixtureGoMod = "module nestbox\n\ngo 1.27.4\n"

// wantFailure fails the test unless one of the report's failures contains
// every one of parts.
func wantFailure(t *testing.T, r *report, parts ...string) {
	t.Helper()
	for _, f := range r.failures {
		all := true
		for _, p := range parts {
			if !strings.Contains(f, p) {
				all = false
				break
			}
		}
		if all {
			return
		}
	}
	t.Errorf("no failure containing %q; failures: %q", parts, r.failures)
}

func wantNoFailures(t *testing.T, r *report) {
	t.Helper()
	if len(r.failures) > 0 {
		t.Errorf("unexpected failures: %q", r.failures)
	}
}

// gitFixture is fixture in a new git repository on branch main, with the
// repository's public-text guard copied in and an allow list for the guard's
// own patterns; files are committed when commit is true.
func gitFixture(t *testing.T, files map[string]string, commit bool) *env {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("..", "check-public.sh"))
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{
		"tools/check-public.sh":    string(script),
		"tools/check-public.allow": "tools/check-public.sh key the guard's own patterns\ntools/check-public.sh host the guard's own patterns\n",
	}
	for k, v := range files {
		all[k] = v
	}
	e := fixture(t, all)
	git(t, e.root, "init", "-q", "-b", "main")
	if commit {
		git(t, e.root, "add", "-A")
		git(t, e.root, "commit", "-q", "-m", "start")
	}
	return e
}

// git runs git in dir with a fixed identity and no hooks or signing, and
// returns its output.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=gate test", "-c", "user.email=gate@example.com",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// writeFile writes content to rel under root, making its folders.
func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
