package integration

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
)

// The keeper is killed as it starts services, of which it had written down no more than
// that they are being started. The next one knows a folder's service and an extension's by
// what the program really starts, and ends them before it starts its own.
func TestServicesWhoseStartWasCutOffAreEndedByTheNextKeeper(t *testing.T) {
	scenario(t)
	m, _, _ := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	dir := filepath.Join(m.home, "ticks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		"nestbox-extension.json": extdir.Head("ticks", "1.0.0", "b") + `, "service": {"run": ["./serve.sh", "--quiet"]}}`,
		"serve.sh":               "#!/bin/sh\ntrap 'exit 0' INT\nwhile :; do sleep 0.1; done\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.termAnswer = "\r"
	if out, code := m.onTerminal("extensions", "add", dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	lay, both := m.p.layout(m.home), []ipc.Service{ipc.Folder("entry"), ipc.Extension("ticks")}
	var st statefile.State
	if !within(onlinePatience, func() bool {
		st, _ = statefile.Load(lay.KeeperFile())
		return st.Services[both[0]].PID != 0 && st.Services[both[1]].PID != 0
	}) {
		t.Fatalf("not both run: %+v\n%s", st.Services, m.systemServiceOutput())
	}
	_ = m.signalSystemService(syscall.SIGKILL)

	left := st.Services
	cut := statefile.NewStarted(lay.KeeperStarted())
	for i := range st.Desired.Specs {
		if p, ok := left[st.Desired.Specs[i].Service]; ok {
			if err := cut.Begin(&st.Desired.Specs[i], p.Start); err != nil {
				t.Fatal(err)
			}
		}
	}
	st.Services, st.Warden = nil, nil
	if err := statefile.Save(lay.KeeperFile(), st); err != nil {
		t.Fatal(err)
	}
	m.startSystemService()
	m.waitEntryOnline("online again", isOnline)
	for _, svc := range both {
		if alive(left[svc].PID) {
			t.Errorf("the service of %s goes on beside a second one\n%s", svc.Name, m.logLines("keeper.leftover", "service.start"))
		}
	}
	if n := strings.Count(m.logLines("keeper.leftover"), `"what":"starting"`); n != 2 {
		t.Errorf("%d services were found by their starts, want 2\n%s", n, m.logLines("keeper.leftover"))
	}
	m.stopSystemService()
}
