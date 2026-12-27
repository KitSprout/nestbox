// Package extdir writes small extensions for the tests of the manifest
// and of the packages that read an installed extension.
package extdir

import (
	"os"
	"path/filepath"
	"testing"
)

// WithEnv is a manifest whose command runs the program tool, with
// environment as its environment.
func WithEnv(environment string) string {
	return `{"interface": 1, "name": "demo", "version": "1.0.0", "brief": "b", "environment": ` + environment + `,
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
	if err := os.WriteFile(filepath.Join(dir, "bin", "tool"), []byte("#!/bin/sh\necho tool \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}
