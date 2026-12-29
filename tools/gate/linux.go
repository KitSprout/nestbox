package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// linuxImage is the container the Linux run uses: the Go release the program
// module names, with git, perl and a C compiler for the race detector.
const linuxImage = "golang:1.27.5"

// linuxCommand is the docker command line that runs gate all in a Linux
// container, over the repository mounted read-only. In a git worktree the
// repository's git folder (gitCommon) lies outside the checkout, so it is
// mounted read-only too, at the same path, where the worktree's .git file
// points. Named volumes keep the module and build caches between runs.
func linuxCommand(root, gitCommon string, more ...string) []string {
	args := []string{"docker", "run", "--rm", "-v", root + ":/src:ro"}
	if gitCommon != "" && gitCommon != root && !strings.HasPrefix(gitCommon, root+string(filepath.Separator)) {
		args = append(args, "-v", gitCommon+":"+gitCommon+":ro")
	}
	return append(args,
		"-v", "nestbox-gate-gomod:/go/pkg/mod",
		"-v", "nestbox-gate-gocache:/root/.cache/go-build",
		"-w", "/src/tools/gate",
		"-e", "NESTBOX_ALL_SEEDS",
		linuxImage,
		"sh", "-c", `git config --global --add safe.directory '*' && go run . all --no-budgets`+strings.Join(append([]string{""}, more...), " "),
	)
}

// stepLinux runs every step again in a Linux container and shows its output.
// The time budgets are set for the development Mac, so there they are
// reported, not enforced.
func stepLinux(e *env, r *report) {
	common, err := e.command(e.root, nil, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		r.fail("git rev-parse --git-common-dir: %v%s", err, lastLines(common, 5))
		return
	}
	var more []string
	if e.noRace {
		more = append(more, "--no-race")
	}
	args := linuxCommand(e.root, strings.TrimSpace(common), more...)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = e.root
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line != "" {
			r.note("%s", line)
		}
	}
	if err != nil {
		r.fail("the Linux run failed (%v); its output is above", err)
	}
}
