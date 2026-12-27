package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The run's keys are removed from the global file; every other byte stays,
// in a file spread over lines and in a one-line one, wherever the key sits.
func TestTrustKeysAreRemovedKeepingEveryOtherByte(t *testing.T) {
	cases := []struct{ in, want string }{
		{ // first, middle and last members
			"{\n  \"a\": 1,\n  \"projects\": {\n    \"/tmp/nblive-1/entry\": {\n      \"hasTrustDialogAccepted\": true\n    },\n" +
				"    \"/Users/you/notes\": {\"x\": [1, 2]},\n    \"/private/tmp/nblive-1/work\": {},\n    \"/Users/you/web\": {}," +
				"\n    \"/tmp/nblive-1\": {\"y\": \"}\\\"{\"}\n  },\n  \"z\": null\n}\n",
			"{\n  \"a\": 1,\n  \"projects\": {\n    \"/Users/you/notes\": {\"x\": [1, 2]},\n    \"/Users/you/web\": {}\n  },\n  \"z\": null\n}\n",
		},
		{ // one line
			`{"projects":{"/Users/you/notes":{},"/tmp/nblive-1/work":{"hasTrustDialogAccepted":true}},"b":2}`,
			`{"projects":{"/Users/you/notes":{}},"b":2}`,
		},
		{ // the only member
			`{"projects": {"/tmp/nblive-1/work": {}}}`,
			`{"projects": {}}`,
		},
	}
	keys := []string{"/tmp/nblive-1/entry", "/private/tmp/nblive-1/work", "/tmp/nblive-1/work", "/tmp/nblive-1"}
	for i, c := range cases {
		path := filepath.Join(t.TempDir(), ".claude.json")
		must(t, os.WriteFile(path, []byte(c.in), 0o640))
		removed, err := removeTrustKeys(path, keys)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		got, _ := os.ReadFile(path)
		if string(got) != c.want {
			t.Errorf("case %d: got\n%s\nwant\n%s", i, got, c.want)
		}
		if len(removed) == 0 {
			t.Errorf("case %d: nothing removed said", i)
		}
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
			t.Errorf("case %d: mode %v", i, fi.Mode().Perm())
		}
	}
}

// A file without the run's keys, or one that is not JSON, is left as it is.
func TestAFileWithoutTheKeysOrNotJSONIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	for _, in := range []string{ownerGlobal, "{not json"} {
		path := filepath.Join(dir, ".claude.json")
		must(t, os.WriteFile(path, []byte(in), 0o600))
		removed, err := removeTrustKeys(path, []string{"/tmp/nblive-1/work"})
		got, _ := os.ReadFile(path)
		if string(got) != in || len(removed) != 0 {
			t.Errorf("changed %q: %v %v", in, removed, err)
		}
		if in != ownerGlobal && err == nil {
			t.Errorf("text that is not JSON gave no error")
		}
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("left files: %v", ents)
	}
}

// The comparison names each difference of the owner's state, and none when
// the state is the same.
func TestTheOwnersStateIsCompared(t *testing.T) {
	g := func(text string) globalState {
		s, err := parseGlobal([]byte(text))
		must(t, err)
		return s
	}
	before := OwnerState{Global: g(ownerGlobal), Agents: []string{"nestbox.keeper.plist"}, Shortcut: "link to x",
		Login: "file a", ServiceLoaded: true, ServiceState: "running", ServicePID: "10"}
	if d := compareOwner(before, before, nil, nil); len(d) != 0 {
		t.Fatalf("differences of the same state: %v", d)
	}
	after := before
	after.Global = g(`{"remoteDialogSeen": false, "projects": {"/Users/you/notes": {"hasTrustDialogAccepted": false},
		"/Users/you/new": {}, "/private/tmp/nblive-1/work": {}}}`)
	after.Agents = []string{"nestbox.keeper.1a2b3c4d.plist", "nestbox.keeper.plist"}
	after.Shortcut, after.Login, after.ServicePID = "absent", "file b", "11"
	d := strings.Join(compareOwner(before, after, []string{"/private/tmp/nblive-1/work"}, nil), "\n")
	for _, want := range []string{
		"the run's key under projects is still there: /private/tmp/nblive-1/work",
		"a key under projects appeared that is not the run's: /Users/you/new",
		"the trust of /Users/you/notes changed from true to false",
		"a key under projects is gone: /Users/you/web",
		"remoteDialogSeen changed from true to false",
		"LaunchAgents/nestbox*: before nestbox.keeper.plist, after nestbox.keeper.1a2b3c4d.plist, nestbox.keeper.plist",
		"~/.local/bin/nestbox: before link to x, after absent",
		"the login file changed",
		"nestbox.keeper restarted: pid 10 before, 11 after",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("no difference %q in\n%s", want, d)
		}
	}
	after = before
	after.ServiceLoaded, after.ServiceState = false, "not loaded"
	if d := strings.Join(compareOwner(before, after, nil, nil), "\n"); !strings.Contains(d, "is not running after the run") {
		t.Errorf("a stopped service is not told: %s", d)
	}
}

// The banned words are found outside quoted parts and the allowed phrases.
func TestTheBannedWords(t *testing.T) {
	cases := map[string]bool{
		"the server is up":                          true,
		"Machines: 2":                               true,
		"two conversations are open":                false,
		"its hooks, MCP servers, permission rules":  false,
		"its hooks, MCP\n  servers, permission":     false,
		"the MCP server and another server":         true,
		"the MCP server is down":                    true,
		"mcpServers              2 servers  user":   false,
		"enabledMcpjsonServers   1 server   user":   false,
		"model                   2 servers  user":   true,
		"--json  machine-readable output":           false,
		`session "a conversation about it" resumed`: false,
		"launchctl said: Could not find the server": false,
		"the services are online":                   false,
		"observer and serverless are not the word":  false,
		"\x1b[1mServer\x1b[22m in bold is the word": true,
	}
	for line, bad := range cases {
		if got := len(wordProblems("standard output", line)) > 0; got != bad {
			t.Errorf("%q: flagged %v, want %v", line, got, bad)
		}
	}
	got := wordProblems("standard output", "its MCP\nservers and\nthe server is up")
	if want := `standard output line 3 uses "server": the server is up`; len(got) != 1 || got[0] != want {
		t.Errorf("got %q, want %q alone", got, want)
	}
}

// Plain form has no escape code; a terminal line fits the window, the
// one-line diagnostics aside.
func TestTheLayoutRules(t *testing.T) {
	long := strings.Repeat("x", 121)
	if p := widthProblems("out", long+"\n", false, 120); len(p) != 0 {
		t.Errorf("plain form has no width: %v", p)
	}
	if p := widthProblems("out", "\x1b[1mA\x1b[22m\n", false, 120); len(p) != 1 {
		t.Errorf("an escape code in plain form: %v", p)
	}
	if p := widthProblems("out", "\x1b[1m"+strings.Repeat("x", 120)+"\x1b[22m\r\n", true, 120); len(p) != 0 {
		t.Errorf("a line of 120 on a terminal of 120: %v", p)
	}
	if p := widthProblems("out", long, true, 120); len(p) != 1 {
		t.Errorf("a line of 121: %v", p)
	}
	path := "/tmp/" + strings.Repeat("x", 130)
	if p := widthProblems("out", "Restore it to\n  "+path+"\nnow?", true, 120); len(p) != 0 {
		t.Errorf("a path wider than the terminal stands on a line of its own: %q", p)
	}
	if p := widthProblems("out", "Restore it to "+path, true, 120); len(p) != 1 {
		t.Errorf("a path with words before it: %q", p)
	}
	if p := widthProblems("out", "error: "+long, true, 120); len(p) != 0 {
		t.Errorf("a diagnostic: %v", p)
	}
}

func TestTheExitCodeCheck(t *testing.T) {
	if p := exitProblem(Result{Code: 0}, 0); p != nil {
		t.Errorf("%v", p)
	}
	if p := exitProblem(Result{Code: 1}, 0); len(p) != 1 || p[0] != "exit code 1, expected 0" {
		t.Errorf("%v", p)
	}
	if p := exitProblem(Result{Code: -1, Problem: "it did not end"}, 0); len(p) != 1 || !strings.Contains(p[0], "it did not end") {
		t.Errorf("%v", p)
	}
}

// The name follows the data location's real path; only the account's
// default place keeps the plain name.
func TestTheSystemServiceName(t *testing.T) {
	def := "/Users/you/Library/Application Support/nestbox"
	if k, b := namesFor(def, def); k != defaultKeeperLabel || b != defaultBootLabel {
		t.Errorf("the default place: %s %s", k, b)
	}
	k, _ := namesFor("/tmp/nblive-x/data/nestbox", def)
	if !ownLabel.MatchString(k) {
		t.Errorf("another place: %s", k)
	}
	if runtime.GOOS == "darwin" {
		if k2, _ := namesFor("/private/tmp/nblive-x/data/nestbox", def); k2 != k {
			t.Errorf("two spellings of one place: %s %s", k, k2)
		}
	}
	// The id is the first eight hex digits of the SHA-256 of the real path
	// (printf %s /nonexistent-livecheck/a | shasum -a 256).
	if k, _ := namesFor("/nonexistent-livecheck/a", def); k != "nestbox.keeper.2eb052c4" {
		t.Errorf("id: %s", k)
	}
}

// Only a label of an install of its own may be acted on.
func TestOnlyTheRunsOwnLabelIsActedOn(t *testing.T) {
	for label, ok := range map[string]bool{"nestbox.keeper": false, "nestbox.boot.1a2b3c4d": false,
		"nestbox.keeper.1a2b3c4d": true, "nestbox.keeper.1A2B3C4D": false, "nestbox.keeper.1a2b3c4d.x": false} {
		if got := checkOwnTarget(label) == nil; got != ok {
			t.Errorf("%s: allowed %v", label, got)
		}
	}
	if err := (realLaunchd{}).Bootout(t.Context(), "user/501/nestbox.keeper"); err == nil {
		t.Errorf("bootout of the default label was not refused")
	}
	if err := (realLaunchd{}).Bootstrap(t.Context(), "user/501", "/x/nestbox.keeper.plist"); err == nil {
		t.Errorf("bootstrap of the default definition was not refused")
	}
}

func TestSpellingsOfATemporaryPath(t *testing.T) {
	s := strings.Join(spellings("/tmp/nblive-x/work"), " ")
	for _, want := range []string{"/tmp/nblive-x/work", "/private/tmp/nblive-x/work"} {
		if !strings.Contains(s, want) {
			t.Errorf("%s lacks %s", s, want)
		}
	}
	if projectDirName("/private/tmp/nblive-x.y") != "-private-tmp-nblive-x-y" {
		t.Errorf("project folder name")
	}
	if safeRoot("/tmp/nblive-x/..") || safeRoot("/tmp") || !safeRoot("/private/tmp/nblive-ab12") {
		t.Errorf("the run folder's form")
	}
}

// The process list keeps the lines that name a path in the run folder, in
// either spelling, and no other.
func TestTheProcessesUnderTheRunFolder(t *testing.T) {
	ps := "  101 /usr/bin/login\n" +
		"  202 /private/tmp/nblive-r1/data/nestbox/versions/claude/2.1.345/claude remote-control\n" +
		"  303 /tmp/nblive-r10/data/nestbox/bin/nestbox keeper\n" +
		"  404 /tmp/nblive-r1/data/nestbox/bin/nestbox keeper\n"
	got := linesUnder(ps, spellings("/tmp/nblive-r1"))
	want := []string{"202 /private/tmp/nblive-r1/data/nestbox/versions/claude/2.1.345/claude remote-control",
		"404 /tmp/nblive-r1/data/nestbox/bin/nestbox keeper"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q", got)
	}
}
