package claudecli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
	"nestbox/internal/fsx"
)

func TestWhereAFoldersTrustIsRecordedIsAskedOfClaudeCode(t *testing.T) {
	for name, c := range map[string]struct {
		printed string
		want    claudetext.Trust
		fails   bool
		gone    bool // the answer shows that the version no longer has the question
	}{
		"in a repository":      {`{"trusted":false,"directory":"/s/web/docs","root":"/s/web","may_renew_sign_in":true}`, claudetext.Trust{Root: "/s/web"}, false, false},
		"outside a repository": {`{"trusted":true,"directory":"/s/plain"}`, claudetext.Trust{Trusted: true, Root: "/s/plain"}, false, false},
		"another form":         {`{"state":"trusted"}`, claudetext.Trust{}, true, true},
		"no JSON":              {"Trusted.", claudetext.Trust{}, true, false},
		"a refused option":     {"refused", claudetext.Trust{}, true, true},
		"another error":        {"", claudetext.Trust{}, true, false},
	} {
		got, err := newTestCLI(t, fakeControl{Trust: c.printed, TrustRefused: c.printed == "refused"}).WorkspaceTrust(context.Background(), t.TempDir())
		if got != c.want || (err != nil) != c.fails {
			t.Errorf("%s: %+v %v, want %+v", name, got, err, c.want)
		}
		if errors.Is(err, ErrNoTrustQuery) != c.gone {
			t.Errorf("%s: %v, and the question is gone: %v", name, err, c.gone)
		}
	}
}

// realClaude names real Claude Code executables, their full paths divided by
// colons, that the test below runs, as one in claudecheck does. Without it both
// are skipped: no other test starts one.
const realClaude = "NESTBOX_REAL_CLAUDE"

// A real Claude Code names for each folder the root that fsx.TrustKey works
// out, which nestbox goes by where the command is missing. The one known
// difference, a worktree of a bare repository, is still there. The folders,
// the home and the config folder are the test's own; no hook runs and no
// session begins.
func TestARealClaudeCodeRecordsTheTrustWhereTheDocumentedRuleSays(t *testing.T) {
	exes := filepath.SplitList(os.Getenv(realClaude))
	if len(exes) == 0 {
		t.Skip(realClaude + " names no real Claude Code")
	}
	base, err := fsx.RealPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(base, name) }
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "maintenance.auto=false", "-c", "gc.auto=0"}, args...)...)
		cmd.Dir, cmd.Env = base, []string{"HOME=" + base, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
	}
	for _, d := range []string{"plain", "repo/docs"} {
		if err := os.MkdirAll(at(d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "repo")
	git("-C", "repo", "commit", "-q", "--allow-empty", "-m", "x")
	git("-C", "repo", "worktree", "add", "-q", at("worktree"))
	git("init", "-q", "repo/nested")
	git("clone", "-q", "--bare", "repo", "bare")
	git("-C", "bare", "worktree", "add", "-q", at("of-bare"))
	for link, to := range map[string]string{"link-plain": "plain", "link-docs": "repo/docs"} {
		if err := os.Symlink(at(to), at(link)); err != nil {
			t.Fatal(err)
		}
	}

	for _, exe := range exes {
		t.Run(filepath.Base(exe), func(t *testing.T) {
			home, config := t.TempDir(), t.TempDir()
			ran := filepath.Join(home, "hook-ran")
			hook := `[{"hooks":[{"type":"command","command":"touch '` + ran + `'"}]}]`
			set := `{"hooks":{"Setup":` + hook + `,"SessionStart":` + hook + `,"UserPromptSubmit":` + hook + `,"SessionEnd":` + hook + `}}`
			if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(set), 0o600); err != nil {
				t.Fatal(err)
			}
			cli, err := New(exe, []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + config, "TMPDIR=" + t.TempDir(),
				"PATH=/usr/bin:/bin", "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1"}, clock.Real(), nil)
			if err != nil {
				t.Fatal(err)
			}
			v, err := cli.Version(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if v.Less(Version{2, 1, 329}) {
				t.Skipf("Claude Code %s has no workspace-trust", v)
			}
			for folder, want := range map[string]string{
				"plain": "plain", "repo": "repo", "repo/docs": "repo", "worktree": "repo", "repo/nested": "repo/nested",
				"link-plain": "plain", "link-docs": "repo", "of-bare": "bare",
			} {
				got, err := cli.WorkspaceTrust(t.Context(), at(folder))
				if err != nil || got.Trusted || got.Root != at(want) {
					t.Errorf("Claude Code %s gives %s %+v (%v), want the root %s, not trusted", v, folder, got, err, at(want))
				}
				key, err := fsx.TrustKey(at(folder))
				if err != nil {
					t.Fatal(err)
				}
				if differs := folder == "of-bare"; (key != got.Root) != differs {
					t.Errorf("%s: Claude Code %s gives the root %s, the documented rule %s; a difference expected: %v",
						folder, v, got.Root, key, differs)
				}
			}
			for what, path := range map[string]string{"a hook ran": ran, "a session began": filepath.Join(config, "projects")} {
				if _, err := os.Stat(path); err == nil {
					t.Errorf("%s: %s", what, path)
				}
			}
		})
	}
}
