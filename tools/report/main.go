// Command report writes one local HTML page about how nestbox does on this
// host: its use, its speed, what it takes and its tests. See README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const usage = `usage: go run . [--days <n>] [--out <file>] [--nestbox <path>] [--data <folder>]
                [--perf <file>] [--tests <file>]

  --days <n>        how far back the report looks (default 7)
  --out <file>      the page (default build/report/nestbox.html)
  --nestbox <path>  the installed nestbox to ask (default: the one on the PATH)
  --data <folder>   its data location (default: the platform's)
  --perf <file>     the figures of tools/perf (default build/perf/latest.json)
  --tests <file>    the results of the gate (default build/gate/tests.json)`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	days := fs.Int("days", 7, "")
	out := fs.String("out", "", "")
	o := options{}
	fs.StringVar(&o.nestbox, "nestbox", "nestbox", "")
	fs.StringVar(&o.data, "data", "", "")
	fs.StringVar(&o.perf, "perf", "", "")
	fs.StringVar(&o.tests, "tests", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *days < 1 {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, usage)
			return 0
		}
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "report:", err)
		return 1
	}
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return fail(fmt.Errorf("not inside the repository: %v", err))
	}
	build := filepath.Join(strings.TrimSpace(string(top)), "build")
	defaults := func(p *string, parts ...string) {
		if *p == "" {
			*p = filepath.Join(append([]string{build}, parts...)...)
		}
	}
	defaults(out, "report", "nestbox.html")
	defaults(&o.perf, "perf", "latest.json")
	defaults(&o.tests, "gate", "tests.json")
	if o.data == "" {
		if o.data, err = dataLocation(runtime.GOOS, os.Getenv); err != nil {
			return fail(err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	now := time.Now()
	since := now.AddDate(0, 0, -*days)
	src := collect(ctx, o, since, now)
	if ctx.Err() != nil {
		return fail(errors.New("interrupted"))
	}
	page, err := render(judge(src, now))
	if err != nil {
		return fail(err)
	}
	file, err := filepath.Abs(*out)
	if err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return fail(err)
	}
	if err := os.WriteFile(file, page, 0o600); err != nil { // it names the host and its folders
		return fail(err)
	}
	if err := os.Chmod(file, 0o600); err != nil { // a file that was there kept its mode
		return fail(err)
	}
	for _, m := range src.missing {
		fmt.Fprintln(stderr, "not in the report:", m)
	}
	fmt.Fprintln(stdout, file)
	return 0
}

// dataLocation is where a plain install of this account keeps its data.
func dataLocation(goos string, getenv func(string) string) (string, error) {
	base := ""
	for _, v := range []string{"NESTBOX_DATA_HOME", "XDG_DATA_HOME"} {
		if d := getenv(v); filepath.IsAbs(d) && base == "" && (v != "XDG_DATA_HOME" || goos == "linux") {
			base = d
		}
	}
	if base == "" {
		home := getenv("HOME")
		if home == "" {
			return "", errors.New("HOME is not set: name the data location with --data")
		}
		if base = filepath.Join(home, ".local", "share"); goos == "darwin" {
			base = filepath.Join(home, "Library", "Application Support")
		}
	}
	return filepath.Join(base, "nestbox"), nil
}
