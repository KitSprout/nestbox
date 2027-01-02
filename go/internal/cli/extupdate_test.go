package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

// tagged commits files to the git repository in dir, which it makes when
// there is none, and tags them as version; a file "" is removed. One git
// writes the commit and its tag (add, commit and tag are three, and starting
// a program is what these tests wait for), so dir has no working files.
func tagged(t *testing.T, dir, version string, files map[string]string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	git := func(input string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env, cmd.Stdin = dir, testGitEnv(dir), strings.NewReader(input)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	const branch = "refs/heads/main"
	from := "from " + branch + "^0\n"
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		git("", "-c", "init.defaultBranch=main", "init", "--quiet")
		from = ""
	}
	message := "v" + version
	var in strings.Builder
	fmt.Fprintf(&in, "commit %s\ncommitter t <t@example.com> 1767225600 +0000\ndata %d\n%s\n%s", branch, len(message), message, from)
	for name, text := range files {
		if text == "" {
			fmt.Fprintf(&in, "D %s\n", name)
			continue
		}
		fmt.Fprintf(&in, "M 100755 inline %s\ndata %d\n%s\n", name, len(text), text)
	}
	fmt.Fprintf(&in, "\nreset refs/tags/%s\nfrom %s\n\ndone\n", message, branch)
	git(in.String(), "fast-import", "--quiet", "--done")
}

func testGitEnv(home string) []string {
	return append([]string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}, extdir.GitAtRest...)
}

// fetchedManifest is version of an extension whose go prints its version (sh
// reads it: the first start of a file just written waits for a check on
// macOS, a third of a second and more when other programs are being built);
// more is added to its commands, settings to its settings.
func fetchedManifest(version, more, settings string) string {
	return extdir.Head("fetched", version, "fetched from a repository") + `,
		"settings": [` + settings + `],
		"commands": [{"name": "go", "kind": "query", "brief": "say the version", "run": ["sh", "./go"]},
			{"name": "put", "kind": "action", "brief": "put", "run": ["sh", "./go"]}` + more + `]}`
}

//gate:slow it plays the whole course of one extension and starts git some 35 times; the time is that of the processes
func TestAnExtensionIsAddedFromAnAddressUpdatedAndTakenBack(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	env.Environ = func() []string { return testGitEnv(home) }
	repo := filepath.Join(home, "repo")
	address := "file://" + repo
	script := "#!/bin/sh\necho \"$NESTBOX_EXT_DIR\" | sed 's,.*/,,'\nls \"$NESTBOX_EXT_DATA\" 2>/dev/null\n"
	tagged(t, repo, "1.0.0", map[string]string{manifest.File: fetchedManifest("1.0.0", "", ""), "go": script})

	code, out, errOut := manage(env, []string{"y"}, "extensions", "add", address)
	if code != 0 || !strings.HasPrefix(out, "fetched 1.0.0\n  Fetched from a repository\n  From:  "+address+", tag v1.0.0\n") ||
		!strings.HasSuffix(out, "fetched was added; run 'nestbox help fetched' to see its commands.\n") {
		t.Fatalf("add: %d\n%s%s", code, out, errOut)
	}
	if code, out, _ := runDemo(env, "fetched", "go"); code != 0 || out != "1.0.0\n" {
		t.Errorf("it runs from its version's folder: %d %q", code, out)
	}
	if code, out, _ := manage(env, nil, "extensions", "update", "fetched"); code != 0 || out != "fetched is up to date (version 1.0.0).\n" {
		t.Errorf("up to date: %d %q", code, out)
	}

	// Nothing new to ask: no question. The data is copied first.
	if err := os.WriteFile(filepath.Join(env.Layout.ExtensionData("fetched"), "first"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tagged(t, repo, "1.1.0", map[string]string{manifest.File: fetchedManifest("1.1.0", "", "")})
	if code, out, _ := manage(env, nil, "extensions", "update", "fetched"); code != 0 ||
		out != "fetched was updated from version 1.0.0 to 1.1.0; 'nestbox extensions update fetched --back' goes back.\n" {
		t.Errorf("update: %d %q", code, out)
	}
	if code, out, _ := runDemo(env, "fetched", "go"); code != 0 || out != "1.1.0\nfirst\n" {
		t.Errorf("after the update: %d %q", code, out)
	}

	// A new action and a new setting without a value are asked; without a
	// menu the setting cannot be given.
	tagged(t, repo, "1.2.0", map[string]string{manifest.File: fetchedManifest("1.2.0",
		`, {"name": "drop", "kind": "action", "brief": "drop", "run": ["sh", "./go"]}`, `{"key": "where", "ask": "Where", "type": "path"}`)})
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "update", "fetched"); code != 1 ||
		!strings.HasPrefix(errOut, `error: fetched needs a value for "Where", which is given in a menu`) {
		t.Errorf("update without a menu: %d %q", code, errOut)
	}
	if code, out, _ := inMenu(env, esc, "extensions", "update", "fetched"); code != 0 || !strings.HasSuffix(out, "Not updated.\n") {
		t.Errorf("update cancelled: %d %q", code, out)
	}
	keys := enter + enter + "w" + enter + down + down + enter
	if code, out, _ := inMenu(env, keys, "extensions", "update", "fetched"); code != 0 || !strings.HasPrefix(out, "fetched 1.2.0 adds\n") ||
		!strings.Contains(out, "Claude can drop:  yes\n") || !strings.HasSuffix(out, "fetched was updated from version 1.1.0 to 1.2.0; "+
		"'nestbox extensions update fetched --back' goes back.\n") {
		t.Errorf("update with a menu: %d\n%s", code, out)
	}
	x, err := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "fetched")
	if err != nil || x.Record.Version != "1.2.0" || x.Record.Previous != "1.1.0" || x.Record.Settings["where"] != filepath.Join(home, "w") ||
		!x.Record.Allowed["drop"].All || !x.Record.Allowed["put"].All {
		t.Errorf("the record: %+v %v", x.Record, err)
	}
	if _, err := os.Stat(env.Layout.ExtensionVersion("fetched", "1.0.0")); !os.IsNotExist(err) {
		t.Errorf("1.0.0 is kept: %v", err)
	}

	// A version that fails its check is not switched to.
	tagged(t, repo, "1.3.0", map[string]string{manifest.File: fetchedManifest("1.3.1", "", "")})
	if code, _, errOut := manage(env, nil, "extensions", "update", "fetched"); code != 1 ||
		errOut != "error: fetched stays at version 1.2.0: its manifest says version 1.3.1, its tag v1.3.0\n" {
		t.Errorf("a version that fails: %d %q", code, errOut)
	}

	// --back returns the previous version and its data; the setting stays.
	if err := os.WriteFile(filepath.Join(env.Layout.ExtensionData("fetched"), "second"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := manage(env, nil, "extensions", "update", "fetched", "--back"); code != 0 ||
		out != "fetched went back from version 1.2.0 to 1.1.0, with its data as it was.\n" {
		t.Errorf("back: %d %q", code, out)
	}
	if code, out, _ := runDemo(env, "fetched", "go"); code != 0 || out != "1.1.0\nfirst\n" {
		t.Errorf("after going back: %d %q", code, out)
	}

	// One that runs in place is not updated; every one is tried.
	code, out, errOut = manage(env, nil, "extensions", "update")
	if code != 1 || out != "demo runs in place from ~/demo; a change there takes effect at once.\n" ||
		!strings.HasPrefix(errOut, "error: fetched stays at version 1.1.0: its manifest says version 1.3.1") {
		t.Errorf("update all: %d %q %q", code, out, errOut)
	}
	for args, want := range map[string]string{
		"update demo --back": "error: demo runs in place from ~/demo and has no previous version\n",
		"update --back":      "error: option --back: name the extension to take back\n",
		"update none":        `error: no extension named "none"; run 'nestbox extensions' to list them` + "\n",
	} {
		if _, _, errOut := manage(env, nil, append([]string{"extensions"}, strings.Fields(args)...)...); !strings.HasPrefix(errOut, want) {
			t.Errorf("%s: %q", args, errOut)
		}
	}
	// One that runs in place with a manifest that cannot be read says so.
	if err := os.WriteFile(filepath.Join(env.Layout.Home, "demo", manifest.File), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := manage(env, nil, "extensions", "update", "demo"); code != 1 || out != "" ||
		!strings.HasPrefix(errOut, "error: demo cannot be used: ") {
		t.Errorf("a manifest that cannot be read: %d %q %q", code, out, errOut)
	}

	if code, out, _ := manage(env, []string{"y"}, "extensions", "remove", "fetched"); code != 0 || !strings.Contains(out, "fetched was removed") {
		t.Errorf("remove: %d %q", code, out)
	}
	if entries, _ := os.ReadDir(env.Layout.Extension("fetched")); len(entries) != 1 || entries[0].Name() != "data" {
		t.Errorf("after remove, beside its data: %v", entries)
	}
}

// Nothing newer is there, and the version in use does not work: that is no success.
func TestAnUpdateOfOneWhoseProgramIsGoneEndsWithAnError(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	env.Environ = func() []string { return testGitEnv(home) }
	repo := filepath.Join(home, "repo")
	files := func(name string) map[string]string {
		return map[string]string{manifest.File: extdir.Head(name, "1.0.0", "b") + `, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["./go"]}]}`, "go": "#!/bin/sh\n"}
	}
	tagged(t, repo, "1.0.0", files("fetched"))
	here := files("here")
	writeExtension(t, home, "here", here[manifest.File], map[string]string{"go": here["go"]})
	for name, c := range map[string]struct{ source, program string }{
		"fetched": {"file://" + repo, filepath.Join(env.Layout.ExtensionVersion("fetched", "1.0.0"), "go")},
		"here":    {"./here", filepath.Join(home, "here", "go")},
	} {
		if code, out, errOut := manage(env, []string{"y"}, "extensions", "add", c.source); code != 0 {
			t.Fatalf("add %s: %d\n%s%s", name, code, out, errOut)
		}
		if code, out, errOut := manage(env, nil, "extensions", "update", name); code != 0 {
			t.Errorf("%s, whole: %d %q %q", name, code, out, errOut)
		}
		if err := os.Remove(c.program); err != nil {
			t.Fatal(err)
		}
		if code, out, errOut := manage(env, nil, "extensions", "update", name); code != 1 || !strings.Contains(out+errOut, "go is missing") {
			t.Errorf("%s without its program: %d %q %q", name, code, out, errOut)
		}
	}
}

// A background service that a new version brings is asked about; with no in the menu the
// new version runs without it.
func TestAnUpdateThatBringsAServiceAsksAndGoesOnWithoutIt(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	env.Environ = func() []string { return testGitEnv(home) }
	repo := filepath.Join(home, "repo")
	version := func(version, more string) {
		t.Helper()
		tagged(t, repo, version, map[string]string{"go": "echo " + version + "\n",
			manifest.File: fetchedManifest(version, "", "")[:len(fetchedManifest(version, "", ""))-1] + more + "}"})
	}
	version("1.0.0", "")
	if code, out, errOut := manage(env, []string{"y"}, "extensions", "add", "file://"+repo); code != 0 {
		t.Fatalf("add: %d\n%s%s", code, out, errOut)
	}
	version("1.1.0", `, "service": {"run": ["sh", "-c", "sleep 1000"], "without": "it does not hear of new notes"}`)
	record := func() extform.Record {
		t.Helper()
		x, err := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "fetched")
		if err != nil {
			t.Fatal(err)
		}
		return x.Record
	}

	was := record()
	env.Terminal = false
	if code, out, errOut := manage(env, []string{"y"}, "extensions", "update", "fetched"); code != api.ExitNotAllowed || out != "" || !reflect.DeepEqual(record(), was) {
		t.Errorf("without a terminal: %d %q %q, %+v", code, out, errOut, record())
	}
	env.Terminal = true

	keys := up + enter + down + enter + down + enter // the service: no; Update
	code, out, errOut := inMenu(env, keys, "extensions", "update", "fetched")
	if code != 0 || !strings.HasPrefix(out, "fetched 1.1.0 adds\n  A background service runs all the time and starts with nestbox.\n") || !strings.Contains(out, "Runs its background service:  no\n") ||
		!strings.HasSuffix(out, "fetched is updated to 1.1.0; its service is off: it does not hear of new notes; run 'nestbox extensions start fetched' to turn it on.\n") {
		t.Fatalf("update: %d %q\n%s", code, errOut, out)
	}
	if r := record(); r.Version != "1.1.0" || !r.ServiceOff {
		t.Errorf("the record: %+v", r)
	}
	if _, out, _ := runDemo(env, "fetched", "go"); out != "1.1.0\n" {
		t.Errorf("it runs as %q", out)
	}
	if _, out, _ := runDemo(env, "extensions"); !strings.Contains(out, "\nfetched  1.1.0  ok  off  ") {
		t.Errorf("the list:\n%s", out)
	}
	if code, out, _ := inMenu(env, esc, "extensions", "set", "fetched"); code != 0 || !strings.Contains(out, "Runs its background service") {
		t.Errorf("set: %d\n%s", code, out)
	}
}

// A service that is off at first is said to be so before the question and in the result, has no
// row in the menu of an add, and has no there in the menu of an update that brings it.
//
//gate:slow adds an extension five times and updates three from repositories of their own
func TestAServiceThatIsOffAtFirstIsToldOfAtAnAddAndAnUpdate(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	env.Environ = func() []string { return testGitEnv(home) }
	const (
		off   = `"run": ["sh", "-c", "sleep 1000"], "on": false`
		tells = "\nPermissions\n  A background service runs all the time and starts with nestbox.\nIts background service: off at first\n"
		more  = " Its background service is off: no new files are found; run 'nestbox extensions start watch' to turn it on.\n"
	)
	watch := func(version, service string) string {
		return extdir.Head("watch", version, "watch a folder") + `, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]` + service + `}`
	}
	writeExtension(t, home, "watch", watch("1.0.0", `, "service": {`+off+`, "without": "no new files are found"}`), nil)
	code, out, errOut := manage(env, []string{"y"}, "extensions", "add", "./watch")
	if code != 0 || !strings.Contains(out, tells) || strings.Contains(out, "Runs its background service") ||
		!strings.HasSuffix(out, "watch was added; run 'nestbox help watch' to see its commands."+more) {
		t.Fatalf("add: %d\n%s%s", code, out, errOut)
	}
	if code, out, _ := runDemo(env, "extensions", "-v"); code != 0 || !strings.Contains(out, "\nwatch  1.0.0  ok  off  -  watch a folder\n") ||
		!strings.Contains(out, "\nwatch: its background service is off; 'nestbox extensions start watch' starts it\n") {
		t.Errorf("the list: %d\n%s", code, out)
	}
	if code, out, errOut := manage(env, []string{"y"}, "extensions", "remove", "watch"); code != 0 {
		t.Fatalf("remove: %d\n%s%s", code, out, errOut)
	}
	// In the menu, which has no row for it; and with a manifest that does not say what is missing.
	writeExtension(t, home, "watch", watch("1.0.0", `, "service": {`+off+`}`), nil)
	code, out, errOut = inMenu(env, enter, "extensions", "add", "./watch")
	if code != 0 || !strings.Contains(out, tells) || strings.Contains(out, "Runs its background service") ||
		!strings.HasSuffix(out, "watch was added; run 'nestbox help watch' to see its commands. Its background service is off; run 'nestbox extensions start watch' to turn it on.\n") {
		t.Errorf("add in a menu: %d\n%s%s", code, out, errOut)
	}
	if code, out, errOut := manage(env, nil, "extensions", "start", "watch"); code != 0 || !strings.HasPrefix(out, "watch's background service is ") {
		t.Errorf("start: %d %q %q", code, out, errOut)
	}
	if x, err := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "watch"); err != nil || x.Record.ServiceOff {
		t.Errorf("started: %+v %v", x.Record, err)
	}

	for name, c := range map[string]struct {
		keys string // "" for a terminal that shows no menu
		off  bool
	}{"no menu": {"", true}, "left as it is": {enter, true}, "chosen": {up + enter + up + enter + down + enter, false}} {
		repo := filepath.Join(home, "repo "+name)
		tagged(t, repo, "1.0.0", map[string]string{manifest.File: watch("1.0.0", "")})
		if code, out, errOut := manage(env, []string{"y"}, "extensions", "add", "file://"+repo, "--as", "later"); code != 0 {
			t.Fatalf("add: %d\n%s%s", code, out, errOut)
		}
		tagged(t, repo, "1.1.0", map[string]string{manifest.File: watch("1.1.0", `, "service": {`+off+`, "without": "no new files are found"}`)})
		row, ends := "no", "later is updated to 1.1.0; its service is off: no new files are found; run 'nestbox extensions start later' to turn it on.\n"
		if !c.off {
			row, ends = "yes", "later was updated from version 1.0.0 to 1.1.0; 'nestbox extensions update later --back' goes back.\n"
		}
		if c.keys == "" {
			code, out, errOut = manage(env, []string{"y"}, "extensions", "update", "later")
		} else {
			code, out, errOut = inMenu(env, c.keys, "extensions", "update", "later")
		}
		if code != 0 || !strings.HasPrefix(out, "later 1.1.0 adds\n  A background service runs all the time and starts with nestbox.\n") ||
			!strings.Contains(out, "Runs its background service:  "+row+"\n") || !strings.HasSuffix(out, ends) {
			t.Errorf("update, %s: %d %q\n%s", name, code, errOut, out)
		}
		if x, err := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "later"); err != nil || x.Record.ServiceOff != c.off {
			t.Errorf("%s: %+v %v", name, x.Record, err)
		}
		if code, out, errOut := manage(env, []string{"y"}, "extensions", "remove", "later"); code != 0 {
			t.Fatalf("remove: %d\n%s%s", code, out, errOut)
		}
	}
}

func TestAnUpdateNeverStepsBackToAnEarlierTag(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	env.Environ = func() []string { return testGitEnv(home) }
	repo := filepath.Join(home, "repo")
	tagged(t, repo, "1.0.0", map[string]string{manifest.File: fetchedManifest("1.0.0", "", ""), "go": "#!/bin/sh\n"})
	tagged(t, repo, "1.1.0", map[string]string{manifest.File: fetchedManifest("1.1.0", "", "")})
	if code, out, errOut := manage(env, []string{"y"}, "extensions", "add", "file://"+repo); code != 0 {
		t.Fatalf("add: %d\n%s%s", code, out, errOut)
	}
	drop := exec.Command("git", "tag", "-d", "v1.1.0")
	drop.Dir, drop.Env = repo, testGitEnv(repo)
	if out, err := drop.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if code, _, errOut := manage(env, nil, "extensions", "update", "fetched"); code != 1 || errOut !=
		"error: fetched stays at version 1.1.0: the highest version tag of its repository is v1.0.0, an earlier one\n" {
		t.Errorf("stepped back: %d %q", code, errOut)
	}
	// All of them with --json: one answer, with each failure and what was
	// done to the others.
	code, out, _ := manage(env, nil, "extensions", "update", "--json")
	var answer struct {
		Error api.Error
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil || code != 1 || strings.Contains(out, "errors") ||
		!strings.HasPrefix(answer.Error.Message, "fetched stays at version 1.1.0") ||
		!strings.Contains(answer.Error.Message, ". demo runs in place from ") {
		t.Errorf("all with --json: %d %v\n%s", code, err, out)
	}
}

func TestAnExtensionIsAddedByItsNameOnTheList(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	env.Environ = func() []string { return testGitEnv(home) }
	repo, other := filepath.Join(home, "repo"), filepath.Join(home, "other")
	tagged(t, repo, "1.0.0", map[string]string{manifest.File: fetchedManifest("1.0.0", "", ""), "go": "#!/bin/sh\n"})
	tagged(t, other, "1.0.0", map[string]string{manifest.File: fetchedManifest("1.0.0", "", ""), "go": "#!/bin/sh\n"})

	defer extform.SetAvailable(extform.Available{Extensions: []extform.Offered{}})()
	if code, out, errOut := manage(env, nil, "extensions", "available"); code != 0 || out != "" || errOut != "No extensions listed.\n" {
		t.Errorf("an empty list: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := manage(env, nil, "extensions", "add", "fetched"); code != 1 || errOut !=
		"error: no extension named \"fetched\" is listed; one that is not listed is added by its repository's address or its folder (./fetched)\n" {
		t.Errorf("a name with an empty list: %d %q", code, errOut)
	}

	defer extform.SetAvailable(extform.Available{Extensions: []extform.Offered{
		{Name: "fetched", Repository: "file://" + repo, Homepage: "https://fetched.example.com/", Description: "Fetched from a repository."},
		{Name: "renamed", Repository: "file://" + other, Description: "Listed under another name."}}})()
	if code, out, errOut := manage(env, nil, "extensions", "available"); code != 0 || errOut != "" ||
		out != "NAME  DESCRIPTION\nfetched  Fetched from a repository.\nrenamed  Listed under another name.\n" {
		t.Errorf("the list: %d %q %q", code, out, errOut)
	}
	if code, out, _ := manage(env, nil, "extensions", "available", "--json"); code != 0 ||
		!strings.Contains(out, `"repository": "file://`+repo+`"`) || !strings.Contains(out, `"homepage": "https://fetched.example.com/"`) || !strings.Contains(out, `"name": "fetched"`) {
		t.Errorf("the list as JSON: %d %s", code, out)
	}
	if code, _, errOut := manage(env, nil, "extensions", "add", "weather"); code != 1 || !strings.HasPrefix(errOut,
		`error: no extension named "weather" is listed (listed: fetched, renamed); one that is not listed`) {
		t.Errorf("a name that is not listed: %d %q", code, errOut)
	}
	if code, _, errOut := manage(env, []string{"y"}, "extensions", "add", "renamed"); code != 1 ||
		!strings.Contains(errOut, `cannot be installed: the list names it "renamed" and its manifest "fetched"`) {
		t.Errorf("a name the manifest does not have: %d %q", code, errOut)
	}
	if _, err := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "renamed"); err == nil {
		t.Error("the refused extension was installed")
	}
	if code, out, errOut := manage(env, []string{"y"}, "extensions", "add", "fetched"); code != 0 || !strings.Contains(out, "fetched was added") {
		t.Fatalf("add by name: %d\n%s%s", code, out, errOut)
	}
	if x, err := coretest.OpenExtension(env.Layout, manifest.ThisHost("0.3.0"), "fetched"); err != nil || x.Record.Source.Address != "file://"+repo {
		t.Errorf("the record: %+v %v", x, err)
	}
}
