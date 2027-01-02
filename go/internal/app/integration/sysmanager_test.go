package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// sysManager stands in for the system service manager of the platform (launchd,
// systemd, or s6 in a package's container) for one host: the commands by which nestbox install speaks to it are
// scripts in a folder that comes first on that command's PATH. They hand their
// arguments to this process, which starts and stops the host's system service
// as the real one does, and starts it again when it ends by itself.
type sysManager struct {
	m   *host
	dir string // the scripts, and the requests they leave
	end chan struct{}

	mu       sync.Mutex
	loaded   bool   // the system service runs, or is to run again
	file     string // the definition it was loaded from
	throttle bool   // an end is not followed by a new start: a test starts it
	clean    bool   // the test fails when it ended by itself with an error
	asked    []string
	after    string // a restart waits for this file; "": it does not
}

// managerScript hands a command to the manager and gives its answer: the first
// line is the exit status, the rest the output.
const managerScript = `#!/bin/sh
r="${0%/*}/req.$$"
printf '%s\n' "${0##*/} $*" > "$r.new" && mv "$r.new" "$r.in"
while [ ! -e "$r.out" ]; do [ -e "$0" ] || exit 1; sleep 0.02; done
read -r code < "$r.out"
tail -n +2 "$r.out"
rm -f "$r.out"
exit "$code"
`

const managerPoll = 10 * time.Millisecond

// newSysManager makes the stand-in of m; every command of m finds it.
func newSysManager(t *testing.T, m *host) *sysManager {
	t.Helper()
	s := &sysManager{m: m, dir: filepath.Join(m.home, "manager"), end: make(chan struct{})}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"launchctl", "systemctl", "loginctl", "s6-svc", "s6-svstat"} {
		if err := os.WriteFile(filepath.Join(s.dir, name), []byte(managerScript), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m.cmdEnv = append(m.cmdEnv, "PATH="+s.dir+":/usr/bin:/bin")
	ended := make(chan struct{})
	go func() { defer close(ended); s.serve() }()
	t.Cleanup(func() { close(s.end); <-ended }) // before the host's own clean-up
	return s
}

func (s *sysManager) serve() {
	tick := realClock.NewTicker(managerPoll)
	defer tick.Stop()
	for {
		select {
		case <-s.end:
			return
		case <-tick.C():
		}
		reqs, _ := filepath.Glob(filepath.Join(s.dir, "req.*.in"))
		for _, r := range reqs {
			b, _ := os.ReadFile(r)
			args := strings.Fields(string(b))
			if s.waits(args) {
				continue
			}
			_ = os.Remove(r)
			code, out := s.do(args)
			ans := strings.TrimSuffix(r, ".in") + ".out"
			_ = os.WriteFile(ans+".new", []byte(fmt.Sprintf("%d\n%s", code, out)), 0o600)
			_ = os.Rename(ans+".new", ans)
		}
		s.mu.Lock()
		if s.loaded && !s.throttle && !s.runs() {
			if err := s.m.endedWith(); s.clean && err != nil {
				s.m.t.Errorf("the system service ended by itself with %v\n%s", err, s.m.systemServiceOutput())
			}
			s.m.startSystemService()
		}
		s.mu.Unlock()
	}
}

// runs says whether the system service's process runs.
func (s *sysManager) runs() bool {
	s.m.mu.Lock()
	exited := s.m.exited
	s.m.mu.Unlock()
	if exited == nil {
		return false
	}
	select {
	case <-exited:
		return false
	default:
		return true
	}
}

func (s *sysManager) stop() {
	s.loaded = false
	if s.runs() {
		_ = s.m.signalSystemService(syscall.SIGTERM)
	}
}

// do carries out one command: "launchctl <verb> ...", "systemctl --user <verb>
// ..." or "loginctl ..."; or of s6, whose one service here is the keeper's.
func (s *sysManager) do(args []string) (code int, out string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, strings.Join(args, " "))
	tool, args := args[0], args[1:]
	if tool == "systemctl" {
		args = args[1:]
	}
	if strings.HasPrefix(tool, "s6-") && args[len(args)-1] != s6Service {
		return 111, "unable to control " + args[len(args)-1] + ": No such file or directory\n"
	}
	unit := filepath.Join(s.m.home, ".config", "systemd", "user")
	load := func() {
		s.loaded = true
		if !s.runs() {
			s.m.startSystemService()
		}
	}
	not := func(ok bool, code int) int {
		if ok {
			return 0
		}
		return code
	}
	switch args[0] {
	case "print":
		if s.loaded {
			return 0, "path = " + s.file + "\n"
		}
		return 113, "Could not find service\n"
	case "bootstrap":
		s.file = args[2]
		load()
	case "bootout":
		s.stop()
	case "kickstart", "restart":
		s.stop()
		load()
	case "-o": // s6-svstat -o up,wantedup
		return 0, fmt.Sprintf("%t %t\n", s.runs(), s.loaded)
	case "-u", "-d", "-r": // s6-svc, which only signals the supervisor
		if up := args[0] == "-u" || args[0] == "-r" && s.loaded; args[0] == "-u" {
			load()
		} else if s.stop(); up {
			load()
		}
	case "show":
		if args[2] == "UnitPath" {
			return 0, "UnitPath=" + unit + "\n"
		}
		if s.loaded {
			return 0, "FragmentPath=" + filepath.Join(unit, args[len(args)-1]) + "\n"
		}
		return 0, "FragmentPath=\n"
	case "is-enabled":
		return not(s.file != "", 1), ""
	case "is-active":
		return not(s.loaded, 3), ""
	case "enable":
		if args[1] == "--now" {
			s.file = args[2]
			load()
		}
	case "start":
		load()
	case "stop":
		s.stop()
	}
	return 0, ""
}

// restartAfter has a restart that is asked for wait until file holds
// something; "" for one that comes at once.
func (s *sysManager) restartAfter(file string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.after = file
}

// waits says whether args ask for a restart that is to wait.
func (s *sysManager) waits(args []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.after == "" || !slices.Contains(args, "restart") && !slices.Contains(args, "kickstart") {
		return false
	}
	fi, err := os.Stat(s.after)
	return err != nil || fi.Size() == 0
}

// kill ends the system service's process by sig, the services apart, and leaves it down
// until the test starts it again.
func (s *sysManager) kill(sig syscall.Signal) {
	s.m.t.Helper()
	s.mu.Lock()
	s.throttle = true
	s.mu.Unlock()
	s.m.mu.Lock()
	group := s.m.systemService.Process.Pid
	s.m.mu.Unlock()
	_ = s.m.signalSystemService(sig)
	// What is left of its group goes with it, as launchd and systemd see to: the warden. One that
	// the keeper had not written down yet would else go on starting, and could take the socket of
	// the next keeper's warden away.
	if sig == syscall.SIGKILL {
		_ = syscall.Kill(-group, syscall.SIGKILL)
	}
}

// powerLoss ends every process of the host at once.
func (s *sysManager) powerLoss() {
	s.m.t.Helper()
	s.mu.Lock()
	s.throttle = true
	s.mu.Unlock()
	s.m.adopt()
	s.m.mu.Lock()
	pgids := append([]int(nil), s.m.pgids...)
	s.m.mu.Unlock()
	// A process that is being started just as its group is killed can be missed by that, so
	// it is done again until nothing is left, as nothing is once the power has gone.
	if !eventually(func() bool {
		for _, g := range pgids {
			_ = syscall.Kill(-g, syscall.SIGKILL)
		}
		return !s.runs() && len(s.m.group()) == 0
	}) {
		s.m.t.Fatalf("processes still running:%s", s.m.left())
	}
}

// up starts the system service after kill or powerLoss, as the manager does by
// itself or at the next boot.
func (s *sysManager) up() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.throttle, s.loaded = false, true
	if !s.runs() {
		s.m.startSystemService()
	}
}

// down stops the system service as a person does.
func (s *sysManager) down() {
	s.m.t.Helper()
	s.mu.Lock()
	s.loaded = false
	s.mu.Unlock()
	if s.runs() {
		s.m.stopSystemService()
	}
}
