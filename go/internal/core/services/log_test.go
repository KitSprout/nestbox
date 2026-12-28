package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/clocktest"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/ipc"
)

// While a worker writes, what ends meanwhile waits, so that two never write one log at
// once; another service's log is not held up.
func TestOneWorkerWritesALogAtATime(t *testing.T) {
	dir := t.TempDir()
	var works []func() error
	var done []func(error)
	l := NewLog(LogOptions{Clock: clocktest.New(day), Path: func(of ipc.Service) string { return filepath.Join(dir, of.Name) },
		Output: func(_ ipc.Service, f func(serverholder.Output)) { f(serverholder.Output{}) },
		Work:   func(fn func() error, d func(error)) { works, done = append(works, fn), append(done, d) },
		Failed: func(of ipc.Service, err error) { t.Error(of, err) }})
	for pid := 1; pid <= 3; pid++ {
		l.Ended(End{Service: web, PID: pid, At: day, How: "exit 1"})
	}
	l.Ended(End{Service: notes, PID: 9, At: day, How: "exit 1"})
	if len(works) != 2 {
		t.Fatalf("%d workers, want one for each log", len(works))
	}
	for i := 0; i < len(works); i++ {
		done[i](works[i]())
	}
	b, err := os.ReadFile(filepath.Join(dir, web.Name))
	if err != nil {
		t.Fatal(err)
	}
	if text := string(b); len(works) != 3 || strings.Index(text, "pid 1 ") > strings.Index(text, "pid 2 ") || strings.Index(text, "pid 2 ") > strings.Index(text, "pid 3 ") {
		t.Errorf("%d workers wrote\n%s", len(works), text)
	}
}
