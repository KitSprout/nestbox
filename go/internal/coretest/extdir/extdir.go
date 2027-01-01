// Package extdir writes small extensions for the tests of the manifest
// and of the packages that read an installed extension.
package extdir

import (
	"nestbox/internal/coretest/progtest"
	"os"
	"path/filepath"
	"testing"
)

// Interface is the manifest's interface number as a manifest holds it.
const Interface = `"interface": 2`

// Former is that of an interface which is served no more.
const Former = `"interface": 1`

// Head is what every manifest begins with, up to its brief: the caller adds
// the rest, from the comma to the closing brace. The three go in as they
// are, so none holds a quotation mark.
func Head(name, version, brief string) string {
	return `{` + Interface + `, "name": "` + name + `", "version": "` + version + `", "brief": "` + brief + `"`
}

// WithEnv is a manifest whose command runs the program tool, with
// environment as its environment.
func WithEnv(environment string) string {
	return Head("demo", "1.0.0", "b") + `, "environment": ` + environment + `,
		"commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["tool"]}]}`
}

// Dir writes an extension whose manifest file is file with the manifest
// WithEnv(environment) and, in bin/, the program tool.
func Dir(t *testing.T, file, environment string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(WithEnv(environment)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	progtest.Script(t, filepath.Join(dir, "bin", "tool"), `echo tool "$@"`)
	return dir
}

// GitAtRest is for the environment of a test's git: it starts nothing in the background,
// which would go on in a repository that the test copies or takes away.
var GitAtRest = []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=maintenance.auto", "GIT_CONFIG_VALUE_0=false", "GIT_CONFIG_KEY_1=gc.auto", "GIT_CONFIG_VALUE_1=0"}
