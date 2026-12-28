package logx_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/logx"
)

func lines(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

func TestFileSinkWritesJSONLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", "warden.jsonl")
	clk := clocktest.New(t0)
	sink, err := logx.OpenFile(path, clk, 0)
	if err != nil {
		t.Fatal(err)
	}
	log := logx.New(sink, clk, logx.NewLevels(), "core")
	log.Info("start", "Warden started.")
	log.Info("stop", "Warden stopped.")
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	got := lines(t, path)
	if len(got) != 2 || !strings.Contains(got[0], `"op":"start"`) {
		t.Fatalf("lines %q", got)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %o, want 0600", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(path)); fi.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %o, want 0700", fi.Mode().Perm())
	}
}

func TestFileSinkRotatesByCopyAndTruncate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keeper.jsonl")
	clk := clocktest.New(t0)
	sink, err := logx.OpenFile(path, clk, 400)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	log := logx.New(sink, clk, logx.NewLevels(), "keeper")
	for i := range 20 {
		clk.Advance(time.Second)
		log.Info("tick", "A record of some length to fill the file.", "n", i)
	}
	if sink.Err() != nil {
		t.Fatal(sink.Err())
	}
	rotated, _ := filepath.Glob(filepath.Join(dir, "keeper-*.jsonl"))
	if len(rotated) < 3 {
		t.Fatalf("rotated files %v, want several", rotated)
	}
	total := 0
	for _, f := range append(rotated, path) {
		fi, _ := os.Stat(f)
		if fi.Size() > 400 {
			t.Errorf("%s has %d bytes, over the 400-byte limit", f, fi.Size())
		}
		total += len(lines(t, f))
	}
	if total != 20 {
		t.Errorf("%d records across the files, want 20: none lost in rotation", total)
	}
	// The open file was truncated in place, not replaced: writes continue on it.
	sink.SetMaxBytes(0)
	log.Info("tick", "After turning rotation off.")
	if got := lines(t, path); !strings.Contains(got[len(got)-1], "After turning rotation off.") {
		t.Fatalf("last line %q", got[len(got)-1])
	}
}

func TestFileSinkKeepsConcurrentRecordsWhole(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "warden.jsonl")
	clk := clocktest.New(t0)
	sink, _ := logx.OpenFile(path, clk, 2000)
	log := logx.New(sink, clk, logx.NewLevels(), "core")
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 25 {
				log.Info("work", "Concurrent record.", "g", g, "i", i)
			}
		}()
	}
	wg.Wait()
	sink.Close()
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	n := 0
	for _, f := range files {
		for _, l := range lines(t, f) {
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatalf("broken line %q", l)
			}
			n++
		}
	}
	if n != 100 {
		t.Fatalf("%d records, want 100", n)
	}
}

func TestTraceLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks", "hooks-20261212.jsonl")
	tr := logx.Trace{T: t0, Event: "Stop", PID: 7, Session: "sess-1", CID: "c1", PV: 1, Outcome: logx.Spooled,
		Code: "warden_down", Dur: 12 * time.Millisecond, CPU: 3 * time.Millisecond, InputBytes: 512}
	if err := logx.AppendTrace(path, tr); err != nil {
		t.Fatal(err)
	}
	long := tr
	long.Session = strings.Repeat("x", 10000)
	long.Event = ""
	long.Tool = "status"
	if err := logx.AppendTrace(path, long); err != nil {
		t.Fatal(err)
	}
	got := lines(t, path)
	if len(got) != 2 {
		t.Fatalf("lines %d", len(got))
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(got[0]), &m)
	want := map[string]any{"v": float64(1), "t": "2026-12-12T10:00:00.123Z", "event": "Stop", "pid": float64(7),
		"session": "sess-1", "cid": "c1", "pv": float64(1), "outcome": "spooled", "code": "warden_down",
		"dur_ms": float64(12), "cpu_ms": float64(3), "input_bytes": float64(512)}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
	if len(got[1])+1 > logx.TraceLineMax {
		t.Errorf("a trace line of %d bytes exceeds the limit", len(got[1])+1)
	}
	var m2 map[string]any
	if err := json.Unmarshal([]byte(got[1]), &m2); err != nil || m2["tool"] != "status" {
		t.Errorf("long line %v %v", m2, err)
	}
}

func TestATraceThatCannotBeWrittenReturnsAnError(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	_ = os.WriteFile(blocker, nil, 0o600)
	if err := logx.AppendTrace(filepath.Join(blocker, "hooks.jsonl"), logx.Trace{T: t0, Event: "Stop"}); err == nil {
		t.Fatal("no error for an impossible path")
	}
}

// writeAged writes a file of size bytes last modified at mod.
func writeAged(t *testing.T, path string, size int, mod time.Time) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func apply(t *testing.T, s logx.Sweep) {
	t.Helper()
	for _, f := range s.Delete {
		if gone, err := logx.Remove(f); err != nil || !gone {
			t.Fatal(f.Path, gone, err)
		}
	}
}

func names(t *testing.T, dirs ...string) []string {
	t.Helper()
	files, err := logx.ListFiles(dirs...)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		out = append(out, filepath.Base(f.Path))
	}
	sort.Strings(out)
	return out
}

func TestTheTotalCapDeletesTheOldestFilesAcrossChannels(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	clk := clocktest.New(t0)
	sink, err := logx.OpenFile(filepath.Join(logs, "warden.jsonl"), clk, 300)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	log := logx.New(sink, clk, logx.NewLevels(), "core")
	for i := range 40 {
		clk.Advance(time.Minute)
		log.Info("tick", "Filling the log past its total cap.", "i", i)
	}
	// Another channel's older file.
	writeAged(t, filepath.Join(logs, "services", "folder", "web", "service.log"), 200, t0.Add(-time.Hour))
	files, err := logx.ListFiles(logs)
	if err != nil {
		t.Fatal(err)
	}
	for i := range files {
		files[i].Open = files[i].Path == filepath.Join(logs, "warden.jsonl")
	}
	lim := logx.Limits{TotalBytes: 1000}
	plan := logx.PlanSweep(files, lim, clk.Now())
	if !plan.CapReached || len(plan.Delete) == 0 {
		t.Fatalf("plan %+v", plan)
	}
	if filepath.Base(plan.Delete[0].Path) != "service.log" {
		t.Errorf("first deletion %s, want the oldest file of any channel", plan.Delete[0].Path)
	}
	apply(t, plan)
	after, _ := logx.ListFiles(logs)
	var total int64
	for _, f := range after {
		total += f.Size
		if f.Path == filepath.Join(logs, "warden.jsonl") {
			continue
		}
	}
	if total > lim.TotalBytes {
		t.Errorf("%d bytes left, over the cap of %d", total, lim.TotalBytes)
	}
	if _, err := os.Stat(filepath.Join(logs, "warden.jsonl")); err != nil {
		t.Error("the open file was deleted")
	}
	// Under the cap the next sweep deletes nothing.
	if again := logx.PlanSweep(after, lim, clk.Now()); len(again.Delete) != 0 || again.CapReached {
		t.Errorf("second plan %+v", again)
	}
}

func TestTheSmallerOfTheTwoTotalCapsApplies(t *testing.T) {
	lim := logx.Limits{TotalBytes: 500 << 20, PartitionPct: 20, PartitionBytes: 1 << 30}
	if got := lim.TotalCap(); got != (1<<30)/5 {
		t.Errorf("TotalCap = %d, want a fifth of the partition", got)
	}
	lim.PartitionBytes = 100 << 30
	if got := lim.TotalCap(); got != 500<<20 {
		t.Errorf("TotalCap = %d, want the 500 MB cap", got)
	}
	if (logx.Limits{}).TotalCap() != 0 || (logx.Limits{PartitionPct: 20}).TotalCap() != 0 {
		t.Error("caps that are off or unknown give a cap")
	}
}

func TestOldLogFilesAreDeletedAfterTheRetention(t *testing.T) {
	dir := t.TempDir()
	now := t0
	writeAged(t, filepath.Join(dir, "warden-old.jsonl"), 10, now.Add(-31*24*time.Hour))
	writeAged(t, filepath.Join(dir, "hooks", "hooks-20261101.jsonl"), 10, now.Add(-40*24*time.Hour))
	writeAged(t, filepath.Join(dir, "warden-new.jsonl"), 10, now.Add(-24*time.Hour))
	files, _ := logx.ListFiles(dir)
	plan := logx.PlanSweep(files, logx.Limits{Retention: 720 * time.Hour}, now)
	apply(t, plan)
	if got := strings.Join(names(t, dir), " "); got != "warden-new.jsonl" {
		t.Fatalf("left %s", got)
	}
	if plan.CapReached {
		t.Error("retention deletions counted as reaching the cap")
	}
}

func TestCapsTurnedOffTakeNoEffect(t *testing.T) {
	dir := t.TempDir()
	writeAged(t, filepath.Join(dir, "a.jsonl"), 5000, t0.Add(-1000*24*time.Hour))
	writeAged(t, filepath.Join(dir, "b.jsonl"), 5000, t0)
	files, _ := logx.ListFiles(dir)
	if plan := logx.PlanSweep(files, logx.Limits{}, t0); len(plan.Delete) != 0 || plan.CapReached {
		t.Fatalf("with every cap off: %+v", plan)
	}
	clk := clocktest.New(t0)
	sink, _ := logx.OpenFile(filepath.Join(dir, "c.jsonl"), clk, 0)
	defer sink.Close()
	log := logx.New(sink, clk, logx.NewLevels(), "core")
	for range 100 {
		log.Info("tick", "No rotation while the file size cap is off.")
	}
	if rotated, _ := filepath.Glob(filepath.Join(dir, "c-*.jsonl")); len(rotated) != 0 {
		t.Fatalf("rotated with the cap off: %v", rotated)
	}
}

func TestListFilesNeverFollowsSymbolicLinks(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	writeAged(t, filepath.Join(outside, "users-file.txt"), 10, t0.Add(-1000*24*time.Hour))
	_ = os.Symlink(filepath.Join(outside, "users-file.txt"), filepath.Join(dir, "link.txt"))
	_ = os.Symlink(outside, filepath.Join(dir, "linkdir"))
	writeAged(t, filepath.Join(dir, "real.jsonl"), 10, t0)
	if got := strings.Join(names(t, dir), " "); got != "real.jsonl" {
		t.Fatalf("listed %s", got)
	}
	if got := names(t, filepath.Join(dir, "missing")); len(got) != 0 {
		t.Fatalf("a missing directory listed %v", got)
	}
}

func TestRotateCopiesAFileAsideAndEmptiesItInPlace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services", "folder", "web", "debug.log")
	writeAged(t, path, 500, t0.Add(-time.Hour))
	clk := clocktest.New(t0)
	dest, err := logx.Rotate(path, clk)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != 0 {
		t.Fatalf("the file is not empty in place: %v %v", fi, err)
	}
	fi, err := os.Stat(dest)
	if err != nil || fi.Size() != 500 {
		t.Fatalf("the copy: %v %v", fi, err)
	}
	if !logx.IsRotated(dest) || logx.IsRotated(path) {
		t.Errorf("IsRotated(%s) = %v, IsRotated(%s) = %v", dest, logx.IsRotated(dest), path, logx.IsRotated(path))
	}
	if !fi.ModTime().Equal(t0) {
		t.Errorf("the copy's time is %v, want the clock's %v", fi.ModTime(), t0)
	}
	if _, err := logx.Rotate(filepath.Join(dir, "missing.log"), clk); err == nil {
		t.Error("a missing file was rotated")
	}
}

func TestOnlyTheNamesARotationMakesAreRotatedCopies(t *testing.T) {
	for name, want := range map[string]bool{
		"warden-20261201T090000.000Z.jsonl":   true,
		"debug-20261201T090000.000Z-2.log":    true,
		"warden.jsonl":                        false,
		"hooks-20261201.jsonl":                false,
		"service-20261201T09.log":             false,
		"debug-20261201T090000.000Z.log.keep": false,
	} {
		if got := logx.IsRotated(name); got != want {
			t.Errorf("IsRotated(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestAnOpenFileIsEmptiedOnlyWhenNothingElseIsLeftToDelete(t *testing.T) {
	logs := t.TempDir()
	open := filepath.Join(logs, "debug.log")
	writeAged(t, open, 800, t0.Add(-2*time.Hour))
	writeAged(t, filepath.Join(logs, "old.log"), 300, t0.Add(-3*time.Hour))
	files, _ := logx.ListFiles(logs)
	for i := range files {
		files[i].Open = files[i].Path == open
	}
	plan := logx.PlanSweep(files, logx.Limits{TotalBytes: 900}, t0)
	if len(plan.Delete) != 1 || len(plan.Empty) != 0 {
		t.Fatalf("a deletable file was enough: %+v", plan)
	}
	plan = logx.PlanSweep(files, logx.Limits{TotalBytes: 500}, t0)
	if len(plan.Delete) != 1 || len(plan.Empty) != 1 || plan.Empty[0].Path != open {
		t.Fatalf("the open file was not emptied after the rest went: %+v", plan)
	}
	// Retention never touches an open file.
	plan = logx.PlanSweep(files, logx.Limits{Retention: time.Hour}, t0)
	if len(plan.Delete) != 1 || len(plan.Empty) != 0 {
		t.Fatalf("retention plan %+v", plan)
	}
}

// What is added to a log that nobody keeps open is in it or in a copy, whatever the
// sweep does with the file meanwhile; and no file passes the size.
func TestNothingAddedToALogIsLostWhileItIsRotatedAndSwept(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "service.log")
	clk := clocktest.New(t0)
	const writers, each = 4, 200
	var wg sync.WaitGroup
	stop, swept := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(swept)
		for {
			select {
			case <-stop:
				return
			default:
			}
			files, _ := logx.ListFiles(dir)
			for _, f := range files {
				if f.Path != path {
					continue
				}
				if f.Size == 0 {
					if _, err := logx.Remove(f); err != nil {
						t.Error(err)
					}
				} else if _, err := logx.Rotate(path, clk); err != nil {
					t.Error(err)
				}
			}
		}
	}()
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				if err := logx.Append(path, fmt.Appendf(nil, "%d %d\n", w, i), 100, clk); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	<-swept
	seen := map[string]int{}
	files, _ := logx.ListFiles(dir)
	for _, f := range files {
		if f.Size > 100 {
			t.Errorf("%s has %d bytes", f.Path, f.Size)
		}
		for _, l := range lines(t, f.Path) {
			seen[l]++
		}
	}
	for w := range writers {
		for i := range each {
			if l := fmt.Sprintf("%d %d", w, i); seen[l] != 1 {
				t.Fatalf("%q is there %d times", l, seen[l])
			}
		}
	}
}

func TestAFileWrittenSinceItWasListedIsNotDeletedAndNoLinkIsEmptied(t *testing.T) {
	dir := t.TempDir()
	path, kept := filepath.Join(dir, "a.log"), filepath.Join(t.TempDir(), "mine.txt")
	writeAged(t, path, 10, t0)
	writeAged(t, kept, 10, t0)
	files, _ := logx.ListFiles(dir)
	if err := logx.Append(path, []byte("later\n"), 0, clocktest.New(t0)); err != nil {
		t.Fatal(err)
	}
	if gone, err := logx.Remove(files[0]); gone || err != nil {
		t.Fatalf("deleted %v, %v", gone, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if gone, err := logx.Remove(files[0]); gone || err != nil {
		t.Fatalf("a file that is gone: %v, %v", gone, err)
	}
	if err := os.Symlink(kept, path); err != nil {
		t.Fatal(err)
	}
	f := files[0]
	f.ModTime = t0
	if gone, _ := logx.Remove(f); gone {
		t.Error("a link was deleted")
	}
	if err := logx.Empty(f); err == nil {
		t.Error("a link was emptied")
	}
	if fi, err := os.Stat(kept); err != nil || fi.Size() != 10 {
		t.Fatalf("what the link leads to: %v, %v", fi, err)
	}
}
