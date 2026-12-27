package resources

import (
	"os"
	"runtime"

	"nestbox/internal/fsx"
	"nestbox/internal/proc"
)

// ownFigures is what nestbox itself takes, as attributes of the sweep's
// record: once an hour, so that a use that only grows shows over days. The
// keeper is another process, of which only the memory can be read. A
// figure that cannot be read is left out.
func ownFigures(in sweepIn) []any {
	var out []any
	add := func(name string, n int64) { out = append(out, name, n) }
	pids := []int{os.Getpid()}
	if in.KeeperPID > 0 {
		pids = append(pids, in.KeeperPID)
	}
	if rss, err := in.Sys.Resident(pids); err == nil {
		for i, name := range []string{"warden_rss_bytes", "keeper_rss_bytes"}[:len(pids)] {
			if n, ok := rss[pids[i]]; ok {
				add(name, n)
			}
		}
	}
	if cpu := proc.SelfCPU(); cpu > 0 {
		add("warden_cpu_ms", cpu.Milliseconds())
	}
	add("warden_goroutines", int64(runtime.NumGoroutine()))
	if n, err := proc.SelfFiles(); err == nil {
		add("warden_files", int64(n))
	}
	db, err := fsx.Resolve(in.Layout.DB()) // its log lies beside the file that a link leads to
	if err != nil {
		db = in.Layout.DB()
	}
	for _, f := range [][2]string{{"db_bytes", db}, {"wal_bytes", db + "-wal"}} {
		if fi, err := os.Stat(f[1]); err == nil {
			add(f[0], fi.Size())
		}
	}
	if n, err := dirBytes(in.Layout.Logs()); err == nil {
		add("logs_bytes", n)
	}
	return out
}
