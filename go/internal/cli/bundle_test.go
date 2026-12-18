package cli

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

var bundleCode = events.Define("bundle_test_event", events.Action, events.Doc("An event for the bundle test."))

func readBundle(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		out[h.Name] = string(b)
	}
}

func (w *logWorld) bundle(args ...string) (result, map[string]string) {
	w.t.Helper()
	dir := w.t.TempDir()
	var out, errOut safeBuffer
	code := Run(Env{Decls: logsDecls(), Stdout: &out, Stderr: &errOut, Zone: nil, Clock: w.clk, Layout: w.lay, Version: "1.2.3",
		Reader: 1, OutDir: dir}, append([]string{"diag", "bundle"}, args...))
	res := result{code, out.String(), errOut.String()}
	m := regexp.MustCompile(`^(\S+) is written \(`).FindStringSubmatch(res.out)
	if m == nil {
		return res, nil
	}
	if filepath.Dir(m[1]) != dir {
		w.t.Fatalf("archive %s is not in %s", m[1], dir)
	}
	return res, readBundle(w.t, m[1])
}

func TestBundleHoldsLogsStatusVersionsSettingsAndTheKeeperState(t *testing.T) {
	w := newLogWorld(t)
	w.seed()
	for path, text := range map[string]string{
		w.lay.StatusJSON():     `{"state":"ok"}`,
		w.lay.KeeperState():    `{"desired":[]}`,
		w.lay.HostSettings():   "schema = 1\n[update]\ncheck_interval = \"24h\"\napi_token = \"abc123\"\n",
		w.lay.FolderSettings(): "[[folder]]\nshort = \"web\"\n[folder.env]\nGITHUB_TOKEN = \"ghp_x\"\nsecrets = [\n  \"one\",\n  \"two\",\n]\nkeep = 1\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res, files := w.bundle()
	if res.code != 0 || files == nil {
		t.Fatalf("%+v", res)
	}
	for _, name := range []string{"logs/warden.jsonl", "logs/keeper.jsonl", "logs/warden-20261212T100000.000Z.jsonl", "status.json",
		"keeper-state.json", "versions.json", "settings/host.toml", "settings/folders.toml"} {
		if _, ok := files[name]; !ok {
			t.Errorf("no %s among %v", name, keysOf(files))
		}
	}
	contains(t, "versions", files["versions.json"], `"nestbox": "1.2.3"`)
	host, folders := files["settings/host.toml"], files["settings/folders.toml"]
	contains(t, "host settings", host, `check_interval = "24h"`, `api_token = "[masked]"`)
	lacks(t, "host settings", host, "abc123")
	contains(t, "folder settings", folders, `GITHUB_TOKEN = "[masked]"`, `short = "web"`, "keep = 1")
	lacks(t, "folder settings", folders, "ghp_x", `"one"`, `"two"`)
	contains(t, "the notes", files["notes.txt"], "events:", "settings/rules.toml: not present")
}

func keysOf(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestBundleKeepsTheEndOfALongLogFromALineStart(t *testing.T) {
	w := newLogWorld(t)
	var recs []logx.Record
	for i := 0; i < 12000; i++ {
		recs = append(recs, logx.Record{T: at(60), Level: logx.Info, Comp: "core", Op: "a.b", Msg: strings.Repeat("x", 100)})
	}
	recs = append(recs, logx.Record{T: at(1), Level: logx.Info, Comp: "core", Op: "a.b", Msg: "The last one."})
	w.write(w.lay.WardenLog(), recs...)
	_, files := w.bundle()
	got := files["logs/warden.jsonl"]
	if len(got) > bundleLogTail || !strings.HasSuffix(strings.TrimSpace(got), `"msg":"The last one."}`) || !strings.HasPrefix(got, "{") {
		t.Fatalf("len %d, starts %.20q", len(got), got)
	}
}

func TestBundleIncludesTheEventsFromTheDatabaseWithoutTheWarden(t *testing.T) {
	w := newLogWorld(t)
	db, err := store.Open(w.lay, store.Options{Reader: 1, Version: "1.2.3", Clock: w.clk})
	if err != nil {
		t.Fatal(err)
	}
	d := decl.New(events.Module)
	events.Declare(d)
	if err := db.Migrate(store.Module{Name: d.Module(), Migrations: d.Migrations()}); err != nil {
		t.Fatal(err)
	}
	st, err := events.New(db, events.Options{Host: "mini", Codes: []decl.Code{bundleCode}, Clock: w.clk})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Emit(context.Background(), bundleCode, events.Occurrence{Folder: "web", What: "web is down."}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, files := w.bundle()
	contains(t, "events", files["events.json"], `"code": "bundle_test_event"`, `"folder": "web"`, `"state": "open"`)
	lacks(t, "notes", files["notes.txt"], "events:")
}

func TestMaskSecretsKeepsCommentsAndOtherKeys(t *testing.T) {
	in := "# the token is below\nname = \"x\"\nPassword='p'\nlist = [\"a\"]\nsecret_list = [\"a\", [\"b\"]]\nafter = 1\n"
	got := MaskSecrets(in)
	want := "# the token is below\nname = \"x\"\nPassword= \"[masked]\"\nlist = [\"a\"]\nsecret_list = \"[masked]\"\nafter = 1\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestBundleWithNoDataStillWritesAnArchiveAndSaysWhatIsLeftOut(t *testing.T) {
	w := newLogWorld(t)
	res, files := w.bundle()
	if res.code != 0 || files == nil {
		t.Fatalf("%+v", res)
	}
	contains(t, "output", res.out, "Left out: status.json: not present", "Left out: events:")
	if _, ok := files["versions.json"]; !ok {
		t.Error("versions.json missing")
	}
}

// The keeper's state holds each service's environment, taken from the login
// shell, tokens included: the bundle keeps the variable names and masks every
// value, and leaves the rest of the state as it is.
func TestBundleMasksTheServicesEnvironmentInTheKeeperState(t *testing.T) {
	w := newLogWorld(t)
	w.seed()
	state := `{"desired":{"specs":[{"folder":"web","exe":"/x/claude","env":["GITHUB_TOKEN=ghp_secret","PATH=/usr/bin:/bin","EMPTY="]}]},"services":{}}`
	if err := os.MkdirAll(filepath.Dir(w.lay.KeeperState()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.lay.KeeperState(), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	res, files := w.bundle()
	if res.code != 0 || files == nil {
		t.Fatalf("%+v", res)
	}
	ks := files["keeper-state.json"]
	contains(t, "keeper state", ks, `GITHUB_TOKEN=[masked]`, `PATH=[masked]`, `EMPTY=`, `"folder": "web"`, `"exe": "/x/claude"`)
	lacks(t, "keeper state", ks, "ghp_secret", "/usr/bin")
}

func TestASecondBundleInTheSameSecondIsWrittenBesideTheFirstNotOverIt(t *testing.T) {
	w := newLogWorld(t)
	w.seed()
	dir := t.TempDir()
	var paths []string
	for range 3 {
		var out, errOut safeBuffer
		code := Run(Env{Decls: logsDecls(), Stdout: &out, Stderr: &errOut, Clock: w.clk, Layout: w.lay, Version: "1.2.3",
			Reader: 1, OutDir: dir}, []string{"diag", "bundle"})
		m := regexp.MustCompile(`^(\S+) is written \(`).FindStringSubmatch(out.String())
		if code != 0 || m == nil {
			t.Fatalf("run %d: exit %d\n%s%s", len(paths)+1, code, out.String(), errOut.String())
		}
		paths = append(paths, m[1])
	}
	if paths[0] == paths[1] || paths[1] == paths[2] || paths[0] == paths[2] {
		t.Errorf("the archives share a name: %v", paths)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 3 {
		t.Errorf("%d files in the folder, want 3", len(ents))
	}
}

// A settings file that is absent is normal (its defaults apply): the archive's
// notes say so, and the text prints no "Left out" line for it.
func TestAnAbsentSettingsFileIsNoLeftOutLine(t *testing.T) {
	w := newLogWorld(t)
	res, files := w.bundle()
	if res.code != 0 || files == nil {
		t.Fatalf("%+v", res)
	}
	lacks(t, "output", res.out, "Left out: settings/")
	contains(t, "the notes", files["notes.txt"], "settings/rules.toml: not present")
}
