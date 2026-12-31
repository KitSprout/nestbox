// Command perf compares how long nestbox's programs take, from their start to
// their end, in the working tree and in an earlier version: the hooks and
// the tool process Claude Code waits for, and the commands a person does.
// See README.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const usage = `usage: go run . [--against <tag>] [--runs <n>] [--json <file>]

  --against <tag>  the version to compare with (default: the newest release tag)
  --runs <n>       runs of each case on each side (default 200)
  --json <file>    where the figures are written (default: build/perf/latest.json)`

// hostsTest is the integration layer's test that keeps the hosts up.
const hostsTest = "TestHostsForComparingVersions"

// hostsPatience is the time the three hosts have to be ready.
const hostsPatience = 3 * time.Minute

func main() {
	if len(os.Args) == 4 && os.Args[1] == "in-session" { // the runner a host's session starts
		if err := serve(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, "perf:", err)
			os.Exit(1)
		}
		return
	}
	fs := flag.NewFlagSet("perf", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	against := fs.String("against", "", "")
	runs := fs.Int("runs", 200, "")
	file := fs.String("json", "", "")
	if err := fs.Parse(os.Args[1:]); err != nil || fs.NArg() != 0 || *runs < 1 {
		fmt.Fprintln(os.Stderr, usage)
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if err := compare(ctx, *against, *runs, *file); err != nil {
		fmt.Fprintln(os.Stderr, "perf:", err)
		os.Exit(1)
	}
}

func progress(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }

// compare builds both versions, brings up a host for each side, measures
// and reports.
func compare(ctx context.Context, against string, runs int, file string) error {
	here, err := os.Getwd()
	if err != nil {
		return err
	}
	repo, err := git(here, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if file == "" {
		file = filepath.Join(repo, "build", "perf", "latest.json")
	} else if file, err = filepath.Abs(file); err != nil {
		return err
	}
	// Under /tmp: the runners' socket must have a short path on macOS.
	dir, err := os.MkdirTemp("/tmp", "nbperf")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	res := result{Schema: 1, OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()}
	exes, err := buildSides(repo, dir, against, &res)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return errors.New("interrupted")
	}
	progress("starting three hosts: %s, the working tree, and the working tree again", res.Old.Ref)
	h, err := startHosts(ctx, repo, dir, exes)
	if err != nil {
		return err
	}
	defer h.stop()
	res.MeasuredAt = time.Now().UTC().Format(time.RFC3339)
	if res.Cases, err = measure(ctx, h, res.Old.Ref, runs); err != nil {
		return err
	}
	res.print(os.Stdout)
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, append(b, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Println("\nwritten to", file)
	return nil
}

// The sides, in the order of every list of three.
const (
	oldSide = iota
	newSide
	sameSide
	sideCount
)

var sideNames = [sideCount]string{"old", "new", "same"}

func buildSides(repo, dir, against string, res *result) (exes [sideCount]string, err error) {
	if against == "" {
		tags, err := git(repo, "tag", "--list", "v*")
		if err != nil {
			return exes, err
		}
		if against = newestTag(strings.Fields(tags)); against == "" {
			return exes, errors.New("the repository has no release tag: name a version with --against (git fetch --tags gets the tags)")
		}
	}
	res.Old.Ref, res.New.Ref = against, "working tree"
	if res.Old.Commit, err = git(repo, "rev-parse", "--short", against+"^{commit}"); err != nil {
		return exes, err
	}
	if res.New.Commit, err = git(repo, "rev-parse", "--short", "HEAD"); err != nil {
		return exes, err
	}
	changed, err := git(repo, "status", "--porcelain", "--", "go")
	if err != nil {
		return exes, err
	}
	if changed != "" {
		res.New.Commit += " and changes"
	}
	progress("building %s and the working tree", against)
	src := filepath.Join(dir, "src")
	if err := os.Mkdir(src, 0o755); err != nil {
		return exes, err
	}
	if err := extract(repo, against, src); err != nil {
		return exes, err
	}
	built := [2]string{filepath.Join(dir, "old"), filepath.Join(dir, "new")}
	for i, from := range []string{filepath.Join(src, "go"), filepath.Join(repo, "go")} {
		if err := compile(from, built[i]); err != nil {
			return exes, err
		}
		info, err := os.Stat(built[i])
		if err != nil {
			return exes, err
		}
		[]*build{&res.Old, &res.New}[i].Bytes = info.Size()
	}
	for side, from := range [sideCount]string{built[0], built[1], built[1]} {
		if exes[side], err = place(from, filepath.Join(dir, sideNames[side]+"-exe")); err != nil {
			return exes, err
		}
	}
	return exes, nil
}

// hosts are the three hosts and the runners inside their sessions.
type hosts struct {
	host    [sideCount]host
	runner  [sideCount]*runner
	hub     *hub
	stdin   io.Closer // closing it ends the hosts
	exited  chan struct{}
	process *os.Process
	log     string
}

func startHosts(ctx context.Context, repo, dir string, exes [sideCount]string) (*hosts, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// "go run" has this program in a folder of its own: a copy beside the
	// rest keeps every path the hosts use in one place.
	program, err := os.ReadFile(self)
	if err != nil {
		return nil, err
	}
	runner := filepath.Join(dir, "perf")
	if err := os.WriteFile(runner, program, 0o755); err != nil {
		return nil, err
	}
	socket := filepath.Join(dir, "socket")
	type side struct {
		Name    string `json:"name"`
		Exe     string `json:"exe"`
		Example string `json:"example"` // the example extension of that side's own version
	}
	orders := struct {
		Runner []string `json:"runner"`
		Sides  []side   `json:"sides"`
	}{Runner: []string{runner, "in-session", socket}}
	for i, exe := range exes {
		from := repo
		if i == oldSide {
			from = filepath.Join(dir, "src") // as buildSides took it out of git
		}
		orders.Sides = append(orders.Sides, side{sideNames[i], exe, filepath.Join(from, "examples", "extensions", "notes")})
	}
	b, err := json.Marshal(orders)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "orders.json"), b, 0o600); err != nil {
		return nil, err
	}
	tests := filepath.Join(dir, "hosts.test")
	layer := filepath.Join(repo, "go", "internal", "app", "integration")
	if out, err := exec.Command("go", "-C", layer, "test", "-c", "-o", tests, ".").CombinedOutput(); err != nil {
		return nil, fmt.Errorf("building the integration layer: %w\n%s", err, out)
	}
	h := &hosts{exited: make(chan struct{}), log: filepath.Join(dir, "hosts.log")}
	if h.hub, err = listen(socket); err != nil {
		return nil, err
	}
	log, err := os.Create(h.log)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cmd := exec.Command(tests, "-test.v", "-test.run", "^"+hostsTest+"$", "-test.timeout", "30m")
	cmd.Dir = layer
	cmd.Env = append(os.Environ(), "NESTBOX_INTEGRATION=1", "NESTBOX_PERF="+dir)
	cmd.Stdout, cmd.Stderr = log, log
	if h.stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h.process = cmd.Process
	go func() {
		_ = cmd.Wait()
		close(h.exited)
	}()
	if err := h.ready(ctx, dir); err != nil {
		h.stop()
		if out, _ := os.ReadFile(h.log); len(out) > 0 && ctx.Err() == nil {
			err = fmt.Errorf("%w\n%s", err, out[max(0, len(out)-4000):])
		}
		return nil, err
	}
	return h, nil
}

// ready waits until every host is described and the runner in its session
// has called.
func (h *hosts) ready(ctx context.Context, dir string) error {
	deadline := time.Now().Add(hostsPatience)
	for side, name := range sideNames {
		for {
			b, err := os.ReadFile(filepath.Join(dir, name+".json"))
			if err == nil {
				if err := json.Unmarshal(b, &h.host[side]); err != nil {
					return err
				}
				break
			}
			if failed, _ := filepath.Glob(filepath.Join(dir, "*.failed")); len(failed) > 0 || time.Now().After(deadline) {
				return errors.New("a host did not come up")
			}
			select {
			case <-ctx.Done():
				return errors.New("interrupted")
			case <-h.exited:
				return errors.New("the hosts ended early")
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	h.hub.l.(*net.UnixListener).SetDeadline(time.Now().Add(30 * time.Second))
	for range sideNames {
		r, err := h.hub.accept()
		if err != nil {
			return fmt.Errorf("a session did not start its runner: %w", err)
		}
		for side, name := range sideNames {
			if name == r.side {
				h.runner[side] = r
			}
		}
	}
	return nil
}

// stop ends the runners and the hosts and waits until the hosts' own
// clean-up is done.
func (h *hosts) stop() {
	h.hub.close()
	for _, r := range h.runner {
		if r != nil {
			r.close()
		}
	}
	h.stdin.Close()
	select {
	case <-h.exited:
	case <-time.After(time.Minute):
		progress("the hosts did not end within a minute; ending them")
		_ = h.process.Signal(syscall.SIGTERM) // it then cleans up without judging
		<-h.exited
	}
}

func (h *hosts) run(ctx context.Context, c benchCase, side int) (sample, error) {
	cmd := c.command(h.host[side])
	if len(cmd.Args) == 0 {
		return sample{Exit: -1, Err: "the plugin has no such hook"}, nil
	}
	if c.inSession {
		return h.runner[side].run(ctx, cmd)
	}
	return run(ctx, cmd), nil
}

// measure runs every case once on each side to see that it works, then
// takes the runs in shuffled rounds.
func measure(ctx context.Context, h *hosts, oldRef string, runs int) ([]caseResult, error) {
	all := cases()
	var jobs []job
	for i, c := range all {
		for side := range sideCount {
			s, err := h.run(ctx, c, side)
			if err != nil {
				return nil, fmt.Errorf("%s on the %s host: %w", c.name, sideNames[side], err)
			}
			wrong := failure(c, s)
			switch {
			case wrong == "":
				jobs = append(jobs, job{c: i, side: side, runs: runs})
			case side == oldSide && absent(wrong):
				progress("%s is left out for %s: %s", c.name, oldRef, wrong)
			default:
				return nil, fmt.Errorf("%s: %s", c.name, wrong)
			}
		}
	}
	progress("measuring %d cases, %d runs each on each host", len(all), runs)
	begun := time.Now()
	times := make([][sideCount][]float64, len(all))
	var hooks [sideCount]int // the measured runs of hooks
	for _, round := range rounds(jobs) {
		for _, j := range round {
			if ctx.Err() != nil {
				return nil, errors.New("interrupted")
			}
			c := all[j.c]
			s, err := h.run(ctx, c, j.side)
			if err != nil {
				return nil, fmt.Errorf("%s on the %s host: %w", c.name, sideNames[j.side], err)
			}
			if wrong := failure(c, s); wrong != "" {
				return nil, fmt.Errorf("%s on the %s host: %s", c.name, sideNames[j.side], wrong)
			}
			times[j.c][j.side] = append(times[j.c][j.side], s.MS)
			if strings.HasPrefix(c.name, "hook ") {
				hooks[j.side]++
			}
		}
	}
	for side, name := range sideNames {
		n, err := takenHooks(h.host[side].Traces, begun)
		if err != nil {
			return nil, fmt.Errorf("the %s host: %w", name, err)
		}
		if n < hooks[side] { // the session's own hooks may add to them
			return nil, fmt.Errorf("the %s host: its trace lines show %d hooks taken by the warden, %d were measured", name, n, hooks[side])
		}
	}
	var out []caseResult
	for i, c := range all {
		out = append(out, judge(c.name, sides{Old: times[i][oldSide], New: times[i][newSide], Same: times[i][sameSide]}))
	}
	return out, nil
}

func failure(c benchCase, s sample) string {
	if s.Exit != 0 {
		return fmt.Sprintf("exit %d %s", s.Exit, firstLine(s.Err))
	}
	if c.wrong != nil {
		return c.wrong(s)
	}
	return ""
}
