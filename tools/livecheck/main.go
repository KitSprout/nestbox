// Command livecheck installs a second, separate nestbox on this Mac against
// the real Claude Code and launchd, drives it through its commands, checks
// what it sees and writes one capture file. See README.md.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func main() {
	os.Exit(mainWith(os.Args[1:], os.Stdout, os.Stderr))
}

// listFlag gathers a flag given several times or with commas.
type listFlag []string

func (f *listFlag) String() string { return strings.Join(*f, ",") }
func (f *listFlag) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*f = append(*f, s)
		}
	}
	return nil
}

func mainWith(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("livecheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c Config
	var dry bool
	var allow listFlag
	fs.StringVar(&c.Exe, "nestbox", "", "the nestbox executable under test, by its full path (required)")
	fs.StringVar(&c.From, "from", "", "an older nestbox executable, by its full path: it is installed first and updated to the one under test")
	fs.StringVar(&c.Root, "root", "", "the run's new folder, /tmp/nblive-<letters and digits> (default: a new random name)")
	fs.StringVar(&c.HostName, "host", "nb-live", "the instance's host name")
	fs.StringVar(&c.Capture, "capture", "", "the capture file (default: livecheck-<time>.txt in the current folder)")
	fs.DurationVar(&c.OnlineWait, "online-wait", 3*time.Minute, "how long a folder may take to come online")
	fs.DurationVar(&c.StepWait, "step-wait", 2*time.Minute, "how long one command may run")
	fs.DurationVar(&c.InstallWait, "install-wait", 15*time.Minute, "how long install and usage may run")
	fs.IntVar(&c.Columns, "columns", 120, "the width of the pseudo-terminal")
	fs.Var(&allow, "allow-event", "an event code that may be open after the restart (repeat, or commas)")
	fs.BoolVar(&dry, "dry-run", false, "print the plan and run nothing")
	fs.BoolVar(&c.Turns, "turns", false, "add the steps that give sessions a model turn each (they spend usage; someone gives the prompts)")
	fs.DurationVar(&c.TurnWait, "turn-wait", 10*time.Minute, "how long one turn may take to end")
	fs.StringVar(&c.Model, "model", "", "the model of the instance's folders, written into their own .claude/settings.json")
	fs.DurationVar(&c.ExpireIn, "expire-in", 3*time.Minute, "the expiry the expiring folder is added with (1m to 30m)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 || c.Exe == "" {
		fmt.Fprintln(stderr, "usage: livecheck --nestbox <full path> [--dry-run] [options]; -h lists the options")
		return 2
	}
	c.AllowEvents = allow
	if c.Model != "" && !validModel.MatchString(c.Model) {
		fmt.Fprintf(stderr, "the model %q is not letters, digits and . - _ [ ]\n", c.Model)
		return 2
	}
	if c.ExpireIn < time.Minute || c.ExpireIn > 30*time.Minute {
		fmt.Fprintf(stderr, "--expire-in %s is not between 1m and 30m\n", c.ExpireIn)
		return 2
	}
	if c.Root == "" {
		b := make([]byte, 4)
		_, _ = rand.Read(b)
		c.Root = "/tmp/nblive-" + hex.EncodeToString(b)
	}
	now := time.Now()
	if c.Capture == "" {
		c.Capture = "livecheck-" + now.Format("20060102-150405") + ".txt"
	}
	if abs, err := filepath.Abs(c.Capture); err == nil {
		c.Capture = abs
	}
	c.Home = os.Getenv("HOME")
	c.AccountHome = c.Home
	if u, err := user.Current(); err == nil && filepath.IsAbs(u.HomeDir) {
		c.AccountHome = u.HomeDir
	}
	c.UID = os.Getuid()
	l := &live{cfg: c, p: PathsOf(c), clk: realClock{}, environ: os.Environ(), tell: stdout}
	if dry {
		l.plan(stdout)
		return 0
	}
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(stderr, "the live check runs on macOS only")
		return 2
	}
	f, err := os.OpenFile(c.Capture, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "the capture file: %v\n", err)
		return 2
	}
	defer f.Close()
	l.out = f
	l.run = &realRunner{dir: l.p.IO, clock: realClock{}}
	l.ld = realLaunchd{}
	l.procs = realProcesses{}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(stdout, "capture: %s\n", c.Capture)
	return l.Run(ctx)
}
