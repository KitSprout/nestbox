package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestImportRules(t *testing.T) {
	const m = "nestbox"
	in := func(name string) string { return m + "/internal/" + name }
	cases := []struct {
		from, to string
		test     bool
		ok       bool
	}{
		// the foundation imports only lower levels
		{in("logx"), in("clock"), false, true},
		{in("clock"), in("logx"), false, false},
		{in("settings"), in("store"), false, false}, // same level
		{in("events"), in("store"), false, true},
		{in("fsx"), in("logx"), false, true},
		{in("docgen"), in("decl"), false, true},
		{in("decl"), in("docgen"), false, false},
		{in("app"), in("docgen"), false, true},
		{in("clock"), in("layout"), false, false},
		// core: the foundation and its own sub-packages; a sub-package never
		// imports the core root
		{in("core"), in("events"), false, true},
		{in("core"), in("core/confirm"), false, true},
		{in("core/change"), in("core/confirm"), false, true},
		{in("core/change"), in("core/socket"), false, true},
		{in("core/change"), in("events"), false, true},
		{in("core/socket"), in("core"), false, false},
		{in("core/change"), in("core"), false, false},
		{in("core/change"), in("folders"), false, false},
		{in("core"), in("folders"), false, false},
		// features: core, foundation, their own sub-packages, never another feature
		{in("folders"), in("core"), false, true},
		{in("folders"), in("core/confirm"), false, true},
		{in("folders"), in("online"), false, false},
		{in("versions/claudever"), in("versions/claudever/rollout"), false, true},
		{in("versions/claudever/repair"), in("versions/claudever/rollout"), false, true},
		{in("versions/claudever/repair"), in("online"), false, false},
		// the two parts of the updates never import each other
		{in("versions/claudever"), in("versions/selfupdate"), false, false},
		{in("versions/selfupdate/x"), in("versions/claudever/repair"), false, false},
		{in("folders"), in("cli"), false, false},
		// front ends: the foundation only
		{in("cli"), in("store"), false, true},
		{in("cli"), in("core"), false, false},
		{in("hook"), in("sessions"), false, false},
		// the keeper: the foundation except the database and events
		{in("keeper"), in("ipc"), false, true},
		{in("keeper"), in("store"), false, false},
		{in("keeper"), in("events"), false, false},
		// app imports everything but test support; main imports only app
		{in("app"), in("folders"), false, true},
		{in("app"), in("keeper"), false, true},
		{in("app"), in("coretest"), false, false},
		{in("app"), in("coretest"), true, true},
		{m, in("app"), false, true},
		{m, in("clock"), false, false},
		// the release tool: the foundation
		{m + "/cmd/nestbox-release", in("releases"), false, true},
		{m + "/cmd/nestbox-release", in("core"), false, false},
		// test support: imports anything, imported only by tests
		{in("coretest"), in("core"), false, true},
		{in("coretest"), in("clocktest"), false, true},
		{m + "/cmd/fakeclaude", in("api"), false, true},
		{m + "/cmd/fakeclaude", in("fakeclaude"), false, true},
		{in("fakeclaude"), in("proc"), false, true},
		{in("claudecli"), in("fakeclaude"), false, false},
		{in("claudecli"), in("fakeclaude"), true, true},
		{in("folders"), in("coretest"), false, false},
		{in("folders"), in("coretest"), true, true},
		{in("clock"), in("clocktest"), true, true},
		// tests keep the package's own rule otherwise
		{in("folders"), in("online"), true, false},
		{in("clock"), in("clock"), true, true}, // an external test imports its package
		// packages the table does not know
		{in("mystery"), in("clock"), false, false},
		{in("clock"), in("mystery"), false, false},
		{m + "/cmd/other", in("clock"), false, false},
	}
	for _, c := range cases {
		reason := importProblem(m, c.from, c.to, c.test)
		if (reason == "") != c.ok {
			t.Errorf("%s -> %s (test %v): problem %q, want allowed %v", c.from, c.to, c.test, reason, c.ok)
		}
	}
}

func TestImportRulesIgnoreOtherModules(t *testing.T) {
	for _, to := range []string{"fmt", "time", "golang.org/x/sys/unix", "nestboxother/x"} {
		if p := importProblem("nestbox", "nestbox/internal/clock", to, false); p != "" {
			t.Errorf("clock -> %s: %q, want allowed", to, p)
		}
	}
}

func TestSizeLimits(t *testing.T) {
	for _, c := range []struct {
		lines      int
		warn, fail bool
	}{{100, false, false}, {3000, false, false}, {3001, true, false}, {5000, true, false}, {5001, false, true}} {
		warn, fail := sizeVerdict(c.lines)
		if warn != c.warn || fail != c.fail {
			t.Errorf("%d lines: warn %v fail %v, want %v %v", c.lines, warn, fail, c.warn, c.fail)
		}
	}
}

// The step on a planted module: each kind of violation is found through go
// list, for imports in files of either platform and in test files.
func TestImportsStepFindsPlantedViolations(t *testing.T) {
	t.Parallel()
	big := "package store\n\n" + strings.Repeat("var _ = 0\n", 5000)
	mid := "package layout\n\n" + strings.Repeat("// line\n", 3000)
	e := fixture(t, map[string]string{
		"go/go.mod":                          fixtureGoMod,
		"go/main.go":                         "package main\n\nimport _ \"nestbox/internal/app\"\n\nfunc main() {}\n",
		"go/internal/app/app.go":             "package app\n\nimport _ \"nestbox/internal/folders\"\n",
		"go/internal/clock/clock.go":         "package clock\n",
		"go/internal/clock/clock_test.go":    "package clock\n\nimport _ \"nestbox/internal/clocktest\"\n",
		"go/internal/clocktest/clocktest.go": "package clocktest\n\nimport _ \"nestbox/internal/clock\"\n",
		"go/internal/layout/layout.go":       mid,
		"go/internal/logx/logx_linux.go":     "package logx\n\nimport _ \"nestbox/internal/events\"\n",
		"go/internal/events/events.go":       "package events\n",
		"go/internal/store/store.go":         big,
		"go/internal/core/core.go":           "package core\n",
		"go/internal/online/online.go":       "package online\n",
		"go/internal/folders/folders.go":     "package folders\n\nimport (\n\t_ \"nestbox/internal/core\"\n\t_ \"nestbox/internal/online\"\n)\n",
		"go/internal/folders/x_test.go":      "package folders_test\n\nimport _ \"nestbox/internal/cli\"\n",
		"go/internal/cli/cli.go":             "package cli\n",
		"go/internal/mystery/mystery.go":     "package mystery\n",
	})
	var r report
	stepImports(e, &r)
	wantFailure(t, &r, "nestbox/internal/logx", "nestbox/internal/events") // upward, linux-only file
	wantFailure(t, &r, "nestbox/internal/folders", "nestbox/internal/online")
	wantFailure(t, &r, "nestbox/internal/folders", "nestbox/internal/cli", "test")
	wantFailure(t, &r, "nestbox/internal/mystery", "not in the layer table", "tools/gate/table.go")
	wantFailure(t, &r, "nestbox/internal/store", "5002 lines")
	if len(r.failures) != 5 {
		t.Errorf("got %d failures, want 5: %q", len(r.failures), r.failures)
	}
	if fmt.Sprint(r.warnings) == "[]" || !strings.Contains(fmt.Sprint(r.warnings), "nestbox/internal/layout") {
		t.Errorf("warnings %q, want one for layout's 3002 lines", r.warnings)
	}
}

func TestImportsStepPassesOnACleanModule(t *testing.T) {
	t.Parallel()
	e := fixture(t, map[string]string{
		"go/go.mod":                  fixtureGoMod,
		"go/main.go":                 "package main\n\nimport _ \"nestbox/internal/app\"\n\nfunc main() {}\n",
		"go/internal/app/app.go":     "package app\n\nimport _ \"nestbox/internal/clock\"\n",
		"go/internal/clock/clock.go": "package clock\n",
	})
	var r report
	stepImports(e, &r)
	wantNoFailures(t, &r)
}

// Code go list would not show: a file behind a custom build tag and a nested
// module, both importing app from where it may not; platform constraints and
// anything under testdata pass.
func TestImportsStepRefusesHiddenCode(t *testing.T) {
	t.Parallel()
	e := fixture(t, map[string]string{
		"go/go.mod":                            fixtureGoMod,
		"go/main.go":                           "package main\n\nimport _ \"nestbox/internal/app\"\n\nfunc main() {}\n",
		"go/internal/app/app.go":               "package app\n\nimport _ \"nestbox/internal/clock\"\n",
		"go/internal/clock/clock.go":           "package clock\n",
		"go/internal/clock/bad_integration.go": "//go:build integration\n\npackage clock\n\nimport _ \"nestbox/internal/app\"\n",
		"go/internal/clock/old.go":             "// +build !linux,ignore\n\npackage clock\n",
		"go/internal/clock/unix.go":            "//go:build unix && !(darwin && arm64)\n\npackage clock\n",
		"go/internal/clock/win.go":             "//go:build windows || (linux && 386)\n\npackage clock\n",
		"go/internal/sessions/go.mod":          "module nestbox/internal/sessions\n\ngo 1.27.4\n",
		"go/internal/sessions/s.go":            "package sessions\n\nimport _ \"nestbox/internal/app\"\n",
		"go/internal/app/testdata/mod/go.mod":  "module fixture\n",
		"go/internal/app/testdata/x.go":        "//go:build integration\n\npackage x\n",
	})
	var r report
	stepImports(e, &r)
	wantFailure(t, &r, "go/internal/clock/bad_integration.go:1:", "uses integration")
	wantFailure(t, &r, "go/internal/clock/old.go:1:", "uses ignore")
	wantFailure(t, &r, "go/internal/sessions/go.mod", "nested module")
	if len(r.failures) != 3 {
		t.Errorf("got %d failures, want 3: %q", len(r.failures), r.failures)
	}
}
