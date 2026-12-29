package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/sysinfo"
)

// An extension's service that prints on its channel without a pause holds up itself alone:
// the warden stays small and answers, another extension that writes 2,000 lines a second
// has each of them answered, the state says what is wrong, a warden that takes over is not
// overrun either, and the extension is removed in the middle of it.
func TestAServiceThatPrintsWithoutAPauseHoldsUpItselfAlone(t *testing.T) {
	scenario(t)
	m, _, _ := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	const asked = 6000
	noise := fmt.Sprintf("connection closed %d", os.Getpid()) // of this test's alone
	const greets = `#!/bin/sh
IFS= read -r l
id=$(printf '%s' "$l" | sed 's/^{"protocol":2,"type":"hello","id":"\([^"]*\)".*/\1/')
printf '{"protocol":2,"type":"hello","id":"%s"}\n' "$id"
`
	add := func(name, serve string) {
		t.Helper()
		dir := filepath.Join(m.home, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for file, text := range map[string]string{
			"nestbox-extension.json": strings.Replace(extdir.Head(name, "1.0.0", "b"), extdir.Interface, `"interface": 2`, 1) + `, "service": {"run": ["./serve.sh"], "channel": "stdio"}}`,
			"serve.sh":               greets + serve,
		} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		m.termAnswer = "\r"
		if out, code := m.onTerminal("extensions", "add", dir); code != 0 {
			t.Fatalf("add %s: exit %d\n%s", name, code, out)
		}
		m.termAnswer = ""
	}
	// Without the brake the warden takes gigabytes while a command waits: the program is
	// ended as soon as that begins.
	const most = 300 << 20
	var large atomic.Int64
	stop := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		for {
			select {
			case <-stop:
				return
			case <-realClock.NewTimer(200 * time.Millisecond).C():
			}
			pid := m.wardenPID()
			if of, _ := sysinfo.Real().Resident([]int{pid}); of[pid] > most {
				large.Store(of[pid])
				_ = exec.Command("pkill", "-KILL", "-f", noise).Run()
			}
		}
	}()
	defer func() { close(stop); <-watched }()
	well := func(when string) string {
		t.Helper()
		start := realClock.Now()
		r := m.command("extensions")
		if n := large.Load(); n > 0 {
			t.Fatalf("%s the warden had %d MB", when, n>>20)
		}
		if took := realClock.Now().Sub(start); r.code != 0 || took > 10*time.Second {
			t.Fatalf("%s a command took %s: %s", when, took, r)
		}
		return r.stdout
	}
	add("noisy", "exec yes '"+noise+"'\n")
	add("busy", `exec 3<&0
cat <&3 > heard &
i=0
while [ $i -lt 30 ]; do
	seq -f '{"protocol":2,"type":"config","id":"c%g"}' $((i * 200 + 1)) $((i * 200 + 200))
	sleep 0.1
	i=$((i + 1))
done
wait
`)
	heard := func() int {
		b, _ := os.ReadFile(m.data("extensions", "busy", "data", "heard"))
		return strings.Count(string(b), `"type":"answer"`)
	}
	out := ""
	if !within(2*commandTime, func() bool {
		out = well("while it prints")
		return heard() == asked && strings.Contains(out, "without a pause")
	}) {
		t.Fatalf("%d of %d requests of the other are answered, and the list says\n%s\n%s", heard(), asked, out, m.logLines("extensions."))
	}
	if strings.Contains(m.logLines("extensions.channel"), "lines_lost") {
		t.Errorf("lines were given up:\n%s", m.logLines("extensions.channel"))
	}
	m.killWarden()
	if !within(commandTime, func() bool { return m.command("extensions").code == 0 }) {
		t.Fatal("the background process did not start again")
	}
	for end := realClock.Now().Add(3 * time.Second); realClock.Now().Before(end); {
		well("after the warden was killed")
	}
	m.termAnswer = "y\r"
	start := realClock.Now()
	if out, code := m.onTerminal("extensions", "remove", "noisy"); code != 0 {
		t.Fatalf("remove: exit %d\n%s", code, out)
	}
	t.Logf("removed within %s", realClock.Now().Sub(start))
	if out := well("once it is removed"); strings.Contains(out, "noisy") || !strings.Contains(out, "busy") {
		t.Errorf("the list after it:\n%s", out)
	}
	m.stopSystemService()
}
