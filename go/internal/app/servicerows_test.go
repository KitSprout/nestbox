package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/resources"
	"nestbox/internal/status"
	"nestbox/internal/sysinfo"
)

// jobs is a module with a kind of service that nothing else of the program knows.
type jobs struct {
	c     core.Core
	names []string
	waits string // why the launch specs cannot be built
}

func (*jobs) Name() string { return "jobs" }
func (*jobs) Declare(d *decl.Decl) {
	d.ServiceKind(decl.ServiceKind{Name: "job", Doc: "A test's.", StatusField: "jobs"})
}
func (j *jobs) Start(c core.Core) error {
	j.c = c
	c.Contribute(core.ServicesBeside(func() (out []ipc.Service) {
		for _, n := range j.names {
			out = append(out, ipc.Service{Kind: "job", Name: n})
		}
		return
	}))
	c.Contribute(core.SpecPartOf(decl.OfKind("job"), func(of ipc.Service, d *core.SpecDraft) {
		if d.Exe = "/x/" + of.Name; j.waits != "" {
			d.WaitFor(j.waits, "not yet")
		}
	}))
	return nil
}

// rows are the rows of the jobs in the status, as its JSON has them, by their names.
func (j *jobs) rows(t *testing.T) (map[string]map[string]any, status.Doc) {
	t.Helper()
	b, err := json.Marshal(status.Build(j.c))
	if err != nil {
		t.Fatal(err)
	}
	var doc status.Doc
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	var field struct{ Services []map[string]any }
	b, _ = json.Marshal(doc.Host["jobs"])
	if err := json.Unmarshal(b, &field); err != nil || field.Services == nil {
		t.Fatalf("host.jobs is %s: %v", b, err)
	}
	out := map[string]map[string]any{}
	for _, r := range field.Services {
		out[r["name"].(string)] = r
	}
	return out, doc
}

// countedProc counts how often the processes are listed.
type countedProc struct {
	*coretest.FakeProc
	lists int
}

func (p *countedProc) List() ([]proc.Info, error) {
	p.lists++
	return p.FakeProc.List()
}

// A kind of service that one module declares is run, and has its record, its log, its
// figures and its row in the full status, without a word of it in any other package.
func TestAKindOfServiceOnlyATestDeclaresHasAllThatEveryKindHas(t *testing.T) {
	const mb = 1 << 20
	sys, procs := &sysinfo.Fixed{}, &countedProc{FakeProc: coretest.NewFakeProc()}
	sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 50 << 30})
	sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 8 << 30})
	of := ipc.Service{Kind: "job", Name: "sort"}
	j := &jobs{names: []string{of.Name}}
	h := coretest.New(t, coretest.Options{Before: func(l layout.Layout) {
		dir := l.ServiceLogs(of.Parts())
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "service-20261201T000000.000Z.log"), make([]byte, 2*mb), 0o600); err != nil {
			t.Fatal(err)
		}
	}}, j, resources.New(resources.WithSysinfo(sys), resources.WithProc(procs)), status.New())
	for i := range 5 {
		h.Keeper.OutputOf(of, fmt.Sprintf("run %d\n", i), "")
		h.Keeper.ExitOf(of, 1)
		h.Settle()
	}
	j.c.Services().OnPurpose(of) // the user restarts it: the keeper's own count goes on
	if err := h.Keeper.Send(ipc.Message{Type: ipc.TypeRestart, Service: of}); err != nil {
		t.Fatal(err)
	}
	h.Keeper.ExitOf(of, 1)
	h.Settle()
	pid := h.Keeper.PIDOf(of)
	if pid == 0 {
		t.Fatal("it does not run")
	}
	procs.Add(proc.Info{PID: pid, PPID: 1, PGID: pid}, proc.Info{PID: 9, PPID: pid, PGID: pid}, proc.Info{PID: 10, PPID: 1, PGID: 10})
	sys.SetResident(map[int]int64{pid: 30 * mb, 9: 10 * mb, 10: 500 * mb})
	listed := procs.lists
	h.Advance(time.Minute)
	if n := procs.lists - listed; n != 1 {
		t.Errorf("the processes were listed %d times for one reading", n)
	}
	rows, doc := j.rows(t)
	log := h.Layout.ServiceLog(of.Parts())
	want := map[string]any{"name": "sort", "state": "running", "reason": nil, "since": rows["sort"]["since"], "restarts": 1.0,
		"memory_mb": 40.0, "logs_mb": 2.0, "log": log, "not_read": []any{}}
	if !reflect.DeepEqual(rows["sort"], want) {
		t.Errorf("the row is %v\nwant %v", rows["sort"], want)
	}
	if b, err := os.ReadFile(log); err != nil || strings.Count(string(b), " ended (exit 1)\nrun ") != 5 {
		t.Errorf("the log: %v\n%s", err, b)
	}
	if src := doc.Sources["jobs.services.sort.memory_mb"]; src.Source == "" || src.ReadAt.IsZero() {
		t.Errorf("the memory is read from %+v", src)
	}
	text := status.Text(doc, time.UTC)
	if !strings.Contains(text, "\nServices of jobs\nNAME  STATE  RESTARTS  MEMORY  LOGS  LOG\nsort  running  1  40 MB  2 MB  "+log+"\n") {
		t.Errorf("the text:\n%s", text)
	}
}

// The states of a service that is no folder's, with why and since when.
func TestARowSaysHowAServiceStands(t *testing.T) {
	j := &jobs{names: []string{"backoff", "bad", "ends", "first", "gone", "held", "off", "runs"}}
	h := coretest.New(t, coretest.Options{}, j, status.New())
	at := h.Clock.Now()
	h.Advance(time.Minute)
	held := h.Clock.Now().UTC().Format(time.RFC3339Nano) // when the holds began
	job := func(name string) ipc.Service { return ipc.Service{Kind: "job", Name: name} }
	two := 2
	h.Keeper.Report(ipc.ServiceProc{Service: job("backoff"), State: ipc.StateBackoff, ExitCode: &two, Since: at})
	refused := ipc.ExitStartRefused
	h.Keeper.Report(ipc.ServiceProc{Service: job("bad"), State: ipc.StateBackoff, ExitCode: &refused, Since: at})
	h.Keeper.Report(ipc.ServiceProc{Service: job("gone"), State: ipc.StateExited, Signal: "killed", Since: at})
	h.Keeper.Report(ipc.ServiceProc{Service: job("runs"), State: ipc.StateRunning, PID: 77, Since: at})
	for name, why := range map[string]string{"held": "not_allowed", "off": ipc.HoldOff} {
		h.Keeper.Report(ipc.ServiceProc{Service: job(name), State: ipc.StateHeld, Since: at})
		j.c.Services().Hold(job(name), why)
	}
	h.Keeper.Report(ipc.ServiceProc{Service: job("ends"), State: ipc.StateRunning, PID: 78, Since: at})
	j.c.Services().Hold(job("ends"), ipc.HoldOff)
	h.Keeper.Report(ipc.ServiceProc{Service: job("first"), State: ipc.StateHeld, Since: at})
	h.Settle()
	if rows, _ := j.rows(t); rows["first"]["state"] != "starting" || rows["first"]["reason"] != nil || rows["first"]["since"] != nil {
		t.Errorf("held by no module, its turn to come: %v", rows["first"])
	}
	j.names, j.waits = append(j.names, "new"), "waiting_preparation"
	j.c.Services().InvalidateSpecs()
	h.Settle()
	rows, _ := j.rows(t)
	since := at.UTC().Format(time.RFC3339Nano)
	for name, want := range map[string][3]any{
		"backoff": {"backoff", "exit 2", since}, "bad": {"backoff", "start_refused", since}, "gone": {"exited", "signal killed", since}, "held": {"held", "not_allowed", held},
		"off": {"off", nil, held}, "ends": {"running", nil, since}, "runs": {"running", nil, since}, "new": {"starting", "waiting_preparation", nil},
	} {
		if r := rows[name]; r["state"] != want[0] || r["reason"] != want[1] || r["since"] != want[2] {
			t.Errorf("%s is %v, want %v", name, r, want)
		}
	}
}

// Before the keeper has said what runs, nobody knows how a service stands.
func TestARowIsUnknownUntilTheKeeperSaysWhatRuns(t *testing.T) {
	j := &jobs{names: []string{"sort"}}
	coretest.New(t, coretest.Options{NoKeeper: true}, j, status.New())
	if rows, _ := j.rows(t); rows["sort"]["state"] != status.StateUnknown {
		t.Errorf("the row is %v", rows["sort"])
	}
}

// A figure is of the service that is there, whatever had its name, and one read long
// ago says when.
func TestTheFiguresAreThoseOfTheServiceThatIsThere(t *testing.T) {
	const mb = 1 << 20
	sys, procs := &sysinfo.Fixed{}, coretest.NewFakeProc()
	sys.SetDisk(sysinfo.Disk{Total: 100 << 30, Free: 50 << 30})
	sys.SetMemory(sysinfo.Memory{Total: 16 << 30, Available: 8 << 30})
	web := ipc.Service{Kind: "job", Name: "web"}
	j := &jobs{names: []string{"web"}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, j, resources.New(resources.WithSysinfo(sys), resources.WithProc(procs)), status.New())
	h.Keeper.Report(ipc.ServiceProc{Service: web, State: ipc.StateRunning, PID: 70, PGID: 70})
	h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 80, PGID: 80})
	procs.Add(proc.Info{PID: 70, PPID: 1, PGID: 70}, proc.Info{PID: 80, PPID: 1, PGID: 80})
	sys.SetResident(map[int]int64{70: 7 * mb, 80: 8 * mb})
	h.Advance(time.Minute)
	rows, doc := j.rows(t)
	if folder := doc.Folders[1]; rows["web"]["memory_mb"] != 7.0 || folder["folder"] != "web" || folder["memory_mb"] != 8.0 {
		t.Errorf("the service %v, the folder %v", rows["web"], folder["memory_mb"])
	}
	if text := status.Text(doc, time.UTC); !strings.Contains(text, "\nServices of jobs\n") {
		t.Errorf("a figure of now says when it was read:\n%s", text)
	}
	src := doc.Sources["jobs.services.web.logs_mb"]
	src.ReadAt = src.ReadAt.Add(-time.Hour)
	doc.Sources["jobs.services.web.logs_mb"] = src
	if text := status.Text(doc, time.UTC); !strings.Contains(text, "\nServices of jobs, read ") {
		t.Errorf("a figure of an hour ago does not say so:\n%s", text)
	}
	j.names = nil
	j.c.Services().InvalidateSpecs()
	h.Advance(time.Minute)
	j.names = []string{"web"}
	if rows, _ = j.rows(t); rows["web"]["memory_mb"] != nil || len(rows["web"]["not_read"].([]any)) != 0 {
		t.Errorf("the figure of a service that was not measured yet: %v", rows["web"])
	}
}
