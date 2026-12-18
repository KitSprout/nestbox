package main

import (
	"path/filepath"
	"strings"
)

// buildTargets are the platforms nestbox is built for.
var buildTargets = []struct{ goos, goarch string }{
	{"darwin", "arm64"}, {"darwin", "amd64"}, {"linux", "amd64"}, {"linux", "arm64"},
}

// stepBuild checks the format of both modules, vets the program for darwin
// and linux, and builds it for every target.
func stepBuild(e *env, r *report) {
	goroot, err := e.command(e.goDir, nil, "go", "env", "GOROOT")
	if err != nil {
		r.fail("go env GOROOT: %v%s", err, lastLines(goroot, 5))
		return
	}
	gofmt := filepath.Join(strings.TrimSpace(goroot), "bin", "gofmt")
	for _, dir := range []string{e.goDir, e.gateDir} {
		out, err := e.command(dir, nil, gofmt, "-l", ".")
		if err != nil {
			r.fail("gofmt in %s: %v%s", rel(e, dir), err, lastLines(out, 20))
			continue
		}
		for _, f := range strings.Fields(out) {
			r.fail("%s is not formatted (run gofmt -w)", filepath.Join(rel(e, dir), f))
		}
	}
	for _, goos := range []string{"darwin", "linux"} {
		if out, err := e.command(e.goDir, []string{"GOOS=" + goos}, "go", "vet", "./..."); err != nil {
			r.fail("go vet for %s:%s", goos, lastLines(out, 30))
		}
	}
	for _, t := range buildTargets {
		env := []string{"CGO_ENABLED=0", "GOOS=" + t.goos, "GOARCH=" + t.goarch}
		if out, err := e.command(e.goDir, env, "go", "build", "./..."); err != nil {
			r.fail("go build for %s/%s:%s", t.goos, t.goarch, lastLines(out, 30))
		}
	}
	if len(r.failures) == 0 {
		r.note("formatted; vetted for darwin and linux; built for %d targets", len(buildTargets))
	}
}

// rel returns path relative to the repository root, for messages.
func rel(e *env, path string) string {
	if p, err := filepath.Rel(e.root, path); err == nil {
		return p
	}
	return path
}
