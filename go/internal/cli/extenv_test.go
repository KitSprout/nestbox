package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/manifest"
)

// envManifest is an extension whose command runs the program tool, which
// only its environment has; entries are its environment.
func envManifest(version, entries string) string {
	return extdir.Head("fetched", version, "needs a tool") + `,
		"environment": [` + entries + `],
		"commands": [{"name": "go", "kind": "query", "brief": "run the tool", "run": ["tool", "-c", "echo made x"]}]}`
}

const (
	// failing is an entry whose setup fails, after a few lines.
	failing = `{"name": "broken", "setup": ["sh", "-c", "echo one; echo two; exit 3"]}`
	// making is an entry whose setup makes the tool in env/bin, a link to a
	// program of the system (see fetchedManifest), and notes where the
	// shared cache is.
	making = `{"name": "made", "setup": ["sh", "-c", "mkdir -p env/bin && ln -sf /bin/sh env/bin/tool && ` +
		`echo \"$XDG_CACHE_HOME\" > cache"], "path": ["env/bin"]}`
)

//gate:slow it starts git and the extension's setup as processes, again for the update; the time is theirs
func TestAnExtensionFromAnAddressIsPreparedRunsWithItsEnvironmentAndIsPreparedAgain(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	env.Environ = func() []string { return testGitEnv(home) }
	repo := filepath.Join(home, "repo")
	address := "file://" + repo
	tagged(t, repo, "1.0.0", map[string]string{manifest.File: envManifest("1.0.0", failing+", "+making)})

	// One that cannot be prepared is not added, and what was fetched goes.
	other := filepath.Join(home, "other")
	tagged(t, other, "1.0.0", map[string]string{manifest.File: envManifest("1.0.0", failing)})
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "add", "file://"+other); code != 1 ||
		!strings.Contains(errOut, "fetched cannot be installed: no environment could be prepared") {
		t.Errorf("an add that cannot be prepared: %d %q", code, errOut)
	}
	if _, err := os.Stat(env.Layout.Extension("fetched")); !os.IsNotExist(err) {
		t.Errorf("what was fetched stays: %v", err)
	}

	code, out, errOut := manage(env, []string{"y"}, "extensions", "add", address)
	if code != 0 || !strings.Contains(out, "  Prepares: broken, running sh -c echo one; echo two; exit 3\n") ||
		!strings.Contains(errOut, "one\ntwo\n") || !strings.Contains(errOut, "Prepared with made.") {
		t.Fatalf("add: %d\n%s%s", code, out, errOut)
	}
	if code, out, errOut := runDemo(env, "fetched", "go"); code != 0 || out != "made x\n" {
		t.Errorf("it runs with its environment: %d %q %q", code, out, errOut)
	}
	dir := env.Layout.ExtensionVersion("fetched", "1.0.0")
	if b, _ := os.ReadFile(filepath.Join(dir, "cache")); strings.TrimSpace(string(b)) != filepath.Join(env.Layout.ExtensionsShared(), "cache") {
		t.Errorf("the shared cache: %q", b)
	}
	if x, err := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "fetched"); err != nil || x.Record.Environment != "made" {
		t.Errorf("the record: %+v %v", x, err)
	}

	// Its environment gone, it does not run, and an update prepares it again.
	if err := os.RemoveAll(filepath.Join(dir, "env")); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runDemo(env, "fetched", "go"); code != 1 ||
		!strings.Contains(errOut, "fetched cannot be used: its environment is missing; run 'nestbox extensions update fetched'") {
		t.Errorf("without its environment: %d %q", code, errOut)
	}
	if code, out, _ := runDemo(env, "extensions", "--json"); code != 0 || !strings.Contains(out, `"reason": "its environment is missing`) {
		t.Errorf("listed: %d %s", code, out)
	}
	if code, out, errOut := manage(env, nil, "extensions", "update", "fetched"); code != 0 ||
		out != "fetched is up to date (version 1.0.0); its environment was prepared with made.\n" {
		t.Errorf("prepared again: %d %q %q", code, out, errOut)
	}
	if code, out, _ := runDemo(env, "fetched", "go"); code != 0 || out != "made x\n" {
		t.Errorf("after it was prepared again: %d %q", code, out)
	}

	// Not usable for another reason, it is not just up to date.
	placed := env.Layout.ExtensionVersion("fetched", "1.0.0")
	if err := os.Rename(placed, placed+".away"); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := manage(env, nil, "extensions", "update", "fetched"); code != 1 || out != "" ||
		!strings.Contains(errOut, "fetched is up to date (version 1.0.0) but cannot be used: its folder "+placed+" is missing") {
		t.Errorf("up to date and not usable: %d %q %q", code, out, errOut)
	}
	if err := os.Rename(placed+".away", placed); err != nil {
		t.Fatal(err)
	}

	// A version that cannot be prepared is not switched to, and its folder goes.
	tagged(t, repo, "1.1.0", map[string]string{manifest.File: envManifest("1.1.0", failing)})
	code, _, errOut = manage(env, nil, "extensions", "update", "fetched")
	if code != 1 || !strings.Contains(errOut, "fetched stays at version 1.0.0: version 1.1.0: no environment could be prepared:\n"+
		"  broken: setup failed (exit 3)\n    one\n    two") {
		t.Errorf("an update that cannot be prepared: %d %q", code, errOut)
	}
	if _, err := os.Stat(env.Layout.ExtensionVersion("fetched", "1.1.0")); !os.IsNotExist(err) {
		t.Errorf("its folder stays: %v", err)
	}
	if code, out, _ := runDemo(env, "fetched", "go"); code != 0 || out != "made x\n" {
		t.Errorf("the version in use runs on: %d %q", code, out)
	}

	// A new version is prepared in its own folder; --back prepares nothing.
	tagged(t, repo, "1.2.0", map[string]string{manifest.File: envManifest("1.2.0", making)})
	if code, out, errOut := manage(env, nil, "extensions", "update", "fetched"); code != 0 || !strings.HasPrefix(out, "fetched was updated from version 1.0.0 to 1.2.0") {
		t.Errorf("update: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := manage(env, nil, "extensions", "update", "fetched", "--back"); code != 0 ||
		strings.Contains(errOut, "Preparing") || !strings.HasPrefix(out, "fetched went back from version 1.2.0 to 1.0.0") {
		t.Errorf("back: %d %q %q", code, out, errOut)
	}
	if x, err := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "fetched"); err != nil || x.Problem != "" ||
		x.Record.Environment != "made" || x.Record.PreviousEnvironment != "made" {
		t.Errorf("the record after back: %+v %v", x, err)
	}

	if code, _, errOut := manage(env, []string{"y"}, "extensions", "remove", "fetched"); code != 0 {
		t.Errorf("remove: %d %q", code, errOut)
	}
	if _, err := os.Stat(env.Layout.ExtensionsShared()); err != nil {
		t.Errorf("the shared folder is kept: %v", err)
	}
}

func TestAnExtensionInPlaceIsPreparedInItsFolder(t *testing.T) {
	env := demo(t, nil)
	folder := filepath.Join(env.Layout.Home, "tool")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(entries string) {
		if err := os.WriteFile(filepath.Join(folder, manifest.File), []byte(envManifest("1.0.0", entries)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(failing)
	if code, out, errOut := runDemo(env, "extensions", "check", folder); code != 0 ||
		out != "fetched 1.0.0 can be installed; its environment is prepared with broken first.\n" {
		t.Errorf("check: %d %q %q", code, out, errOut)
	}
	code, _, errOut := manage(env, []string{"y"}, "extensions", "add", folder)
	if code != 1 || !strings.Contains(errOut, "fetched cannot be installed: no environment could be prepared:\n  broken: setup failed (exit 3)") {
		t.Fatalf("add that cannot be prepared: %d %q", code, errOut)
	}
	if _, err := os.Stat(env.Layout.Extension("fetched")); !os.IsNotExist(err) {
		t.Errorf("something of it stays: %v", err)
	}
	if _, err := os.Stat(filepath.Join(folder, manifest.File)); err != nil {
		t.Errorf("the author's folder was touched: %v", err)
	}

	write(making)
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "add", folder); code != 0 {
		t.Fatalf("add: %d %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(folder, "env", "bin", "tool")); err != nil {
		t.Errorf("not prepared in the author's folder: %v", err)
	}
	if code, out, _ := runDemo(env, "fetched", "go"); code != 0 || out != "made x\n" {
		t.Errorf("run: %d %q", code, out)
	}
	if code, out, errOut := manage(env, nil, "extensions", "update", "fetched"); code != 0 ||
		!strings.HasSuffix(out, "a change there takes effect at once; its environment was prepared with made.\n") {
		t.Errorf("update in place: %d %q %q", code, out, errOut)
	}

	// The entry renamed by its author: the environment is missing until an
	// update prepares it.
	write(strings.Replace(making, `"made"`, `"other"`, 1))
	if code, _, errOut := runDemo(env, "fetched", "go"); code != 1 || !strings.Contains(errOut, "its environment is missing") {
		t.Errorf("an entry gone: %d %q", code, errOut)
	}
	if code, _, errOut := manage(env, nil, "extensions", "update", "fetched"); code != 0 {
		t.Errorf("update: %d %q", code, errOut)
	}
	if code, out, _ := runDemo(env, "fetched", "go"); code != 0 || out != "made x\n" {
		t.Errorf("run after the update: %d %q", code, out)
	}
}

// preparing is a warden whose preparation goes on: each question how the change stands
// finds one more line printed, and at last that it failed.
type preparing struct {
	console.Client
	t      *testing.T
	lines  []string
	shown  *safeBuffer // what the terminal shows
	asked  int
	before int // how much it showed when the preparation began
}

func (p *preparing) Call(req api.Request) (api.Response, error) {
	var a struct {
		ID     string
		Offset int64
	}
	if req.Op != opConfirm && req.Op != opStatus {
		return p.Client.Call(req)
	}
	if err := json.Unmarshal(req.Args, &a); err != nil {
		p.t.Error(err)
	}
	s := map[string]any{"id": a.ID, "state": "applying", "output": "/x/setup.log"}
	if req.Op == opConfirm {
		p.before = len(p.shown.String())
		return api.Reply(s)
	}
	printed := strings.Join(p.lines[:min(p.asked, len(p.lines))], "")
	if got := p.shown.String()[p.before:]; got != printed || a.Offset != int64(len(printed)) {
		p.t.Errorf("with %q printed the terminal shows %q, and asks from %d on", printed, got, a.Offset)
	}
	switch p.asked++; {
	case p.asked <= len(p.lines):
		s["printed"], s["offset"] = p.lines[p.asked-1], len(printed)+len(p.lines[p.asked-1])
	default:
		s["state"], s["reason"], s["offset"] = "failed", "fetched cannot be installed", len(printed)
	}
	return api.Reply(s)
}

func TestWhatASetupPrintsIsShownLineByLineWhileItRuns(t *testing.T) {
	env := demo(t, nil)
	writeExtension(t, env.Layout.Home, "tool", envManifest("1.0.0", failing), nil)
	var out, errOut safeBuffer
	p := &preparing{Client: env.Client, t: t, lines: []string{"one\n", "two\n", "three\n"}, shown: &errOut}
	clk, stop := clocktest.PumpedOf(1)
	defer stop()
	env.Client, env.Clock, env.Stdin, env.Stdout, env.Stderr = p, clk, strings.NewReader("y\n"), &out, &errOut
	if code := Run(env, []string{"extensions", "add", "./tool"}); code != 1 || p.asked <= len(p.lines) ||
		!strings.HasSuffix(errOut.String(), "one\ntwo\nthree\nerror: fetched cannot be installed\n") {
		t.Errorf("%d, asked %d times\n%s%s", code, p.asked, out.String(), errOut.String())
	}
}
