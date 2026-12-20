package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
)

// extensionDecls are the commands that manage extensions, as their module
// declares them, and one command of nestbox's own.
func extensionDecls() []*decl.Decl {
	d := decl.New("extensions")
	d.Command(decl.Command{Name: "extensions check", Synopsis: "nestbox extensions check <path>", Kind: decl.CommandQuery, NoFields: true})
	d.Command(decl.Command{Name: "status", Synopsis: "nestbox status", Kind: decl.CommandQuery})
	return []*decl.Decl{d}
}

// runExtension runs a command line in a home folder of its own.
func runExtension(t *testing.T, home string, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e strings.Builder
	code = Run(Env{Decls: extensionDecls(), Stdout: &o, Stderr: &e, Version: "0.3.0",
		Layout: layout.Layout{Home: home, Data: filepath.Join(home, "data")},
		Getwd:  func() (string, error) { return home, nil }}, args)
	return code, o.String(), e.String()
}

// writeExtension writes an extension in a folder of home.
func writeExtension(t *testing.T, home, folder, manifest string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(home, folder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, extension.File), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExtensionsCheckSaysWhatIsWrong(t *testing.T) {
	home := t.TempDir()
	const one = `{"interface": 1, "name": "NAME", "version": "1.0.0", "brief": "b", "commands": [
		{"name": "go", "kind": "query", "brief": "b", "run": ["./go"]MORE}]}`
	write := func(name, more string, files map[string]string) {
		writeExtension(t, home, "ext", strings.NewReplacer("NAME", name, "MORE", more).Replace(one), files)
	}
	write("notes", "", nil)
	if code, out, errOut := runExtension(t, home, "extensions", "check", "~/ext"); code != 1 || out != "" ||
		errOut != "error: notes 1.0.0 cannot be installed: go is missing\n" {
		t.Errorf("a missing file: %d %q %q", code, out, errOut)
	}
	write("notes", `, "args": [{"name": "A", "brief": ""}]`, nil)
	if code, out, errOut := runExtension(t, home, "extensions", "check", "ext"); code != 1 ||
		!strings.HasPrefix(out, "~/ext has 2 problems:\n  argument 1 of ") || errOut != "error: ~/ext cannot be installed\n" {
		t.Errorf("two problems: %d %q %q", code, out, errOut)
	}
	write("status", `, "stream": true`, map[string]string{"go": "#!/bin/sh\n"})
	code, out, errOut := runExtension(t, home, "extensions", "check", "ext")
	if code != 0 || out != "status 1.0.0 can be installed.\n" || !strings.Contains(errOut, `"go" is turned off: the field "stream"`) ||
		!strings.Contains(errOut, "--as <name>") {
		t.Errorf("warnings: %d %q %q", code, out, errOut)
	}
	if err := os.Remove(filepath.Join(home, "ext", "go")); err != nil {
		t.Fatal(err)
	}
	write("set", "", nil)
	code, out, _ = runExtension(t, home, "extensions", "check", "ext", "--json")
	var f checkForm
	if err := json.Unmarshal([]byte(out), &f); err != nil || code != 1 || f.OK || f.Error == nil || f.Name != "set" || len(f.Warnings) != 1 {
		t.Errorf("as JSON: %d %s", code, out)
	}
}
