package main

import (
	"os"
	"testing"
)

func TestWhatStartsAProgramIsFound(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"package x\n\nimport \"os/exec\"\n\nvar _ = exec.Command\n", "imports os/exec"},
		{"package x\n\nimport run \"os/exec\"\n\nvar _ = run.LookPath\n", "imports os/exec"},
		{"package x\n\nimport exec \"golang.org/x/sys/execabs\"\n\nvar _ = exec.Command\n", "imports golang.org/x/sys/execabs"},
		{"package x\n\nimport \"syscall\"\n\nfunc f() { syscall.RawSyscall(syscall.SYS_EXECVE, 0, 0, 0) }\n", "uses syscall.SYS_EXECVE"},
		{"package x\n\nimport \"golang.org/x/sys/unix\"\n\nconst n = unix.SYS_EXECVEAT\n", "uses unix.SYS_EXECVEAT"},
		{"package x\n\nimport \"syscall\"\n\nconst n = syscall.SYS_POSIX_SPAWN\n", "uses syscall.SYS_POSIX_SPAWN"},
		{"package x\n\nimport \"syscall\"\n\nvar f = syscall.Exec\n", "uses syscall.Exec"}, // taken as a value
		{"package x\n\nimport sys \"syscall\"\n\nfunc f() { sys.ForkExec(\"\", nil, nil) }\n", "uses sys.ForkExec"},
		{"package x\n\nimport \"os\"\n\nfunc f() { os.StartProcess(\"\", nil, nil) }\n", "uses os.StartProcess"},
		{"package x\n\nimport \"golang.org/x/sys/unix\"\n\nfunc f() { unix.Exec(\"\", nil, nil) }\n", "uses unix.Exec"},
		{"package x\n\nimport . \"syscall\"\n\nvar _ = SIGKILL\n", "has a dot import of syscall"},
		{"package x\n\nimport (\n\t\"os\"\n\t\"syscall\"\n)\n\nfunc f() { os.Exit(int(syscall.SIGKILL)) }\n", ""},
		{"package x\n\ntype db struct{ Exec func() }\n\nfunc f(syscall db) { syscall.Exec() }\n", ""},
	} {
		if got, err := startsPrograms("x.go", []byte(c.src)); err != nil || got != c.want {
			t.Errorf("%q: got %q, %v; want %q", c.src, got, err, c.want)
		}
	}
}

func TestStartProblems(t *testing.T) {
	table := []startFile{{path: "internal/a/a.go", what: "a"}, {path: "internal/b/b.go", what: "b", until: "until later"}}
	both := map[string]string{"internal/a/a.go": "imports os/exec", "internal/b/b.go": "uses syscall.Exec"}
	if p := startProblems(table, both, true); len(p) != 0 {
		t.Errorf("a table that matches the tree has problems: %q", p)
	}
	p := startProblems(table, map[string]string{"internal/a/a.go": "imports os/exec", "internal/c/c.go": "imports os/exec"}, true)
	if len(p) != 2 || !hasProblem(p, "go/internal/b/b.go", "take its line out") || !hasProblem(p, "go/internal/c/c.go imports os/exec", "proc.Run") {
		t.Errorf("want one problem about b, which starts nothing, and one about c, which is not listed: %q", p)
	}
	if p := startProblems(table, nil, false); len(p) != 0 {
		t.Errorf("a tree that holds only some packages lacks files: %q", p)
	}
	if p := startProblems(append(table, table[0]), both, true); len(p) != 1 || !hasProblem(p, "stands twice") {
		t.Errorf("a file listed twice: %q", p)
	}
}

// The step on a planted module: a file of either platform that starts a program
// is found; test files, the test support and testdata are free to.
func TestImportsStepFindsWhoStartsPrograms(t *testing.T) {
	t.Parallel()
	src := func(pkg string) string { return "package " + pkg + "\n\nimport _ \"os/exec\"\n" }
	files := map[string]string{
		"go/go.mod":                             fixtureGoMod,
		"go/main.go":                            "package main\n\nimport _ \"nestbox/internal/app\"\n\nfunc main() {}\n",
		"go/internal/app/app.go":                "package app\n",
		"go/internal/proc/run.go":               src("proc"),
		"go/internal/proc/other.go":             "package proc\n",
		"go/internal/logx/logx.go":              "package logx\n",
		"go/internal/logx/start_linux.go":       src("logx"),
		"go/internal/logx/logx_test.go":         src("logx"),
		"go/internal/logx/testdata/x.go":        src("x"),
		"go/internal/fakeclaude/fakeclaude.go":  src("fakeclaude"),
		"go/internal/fakeclaude/sub/sub.go":     src("sub"),
		"go/internal/sysinfo/sysinfo_darwin.go": "package sysinfo\n",
	}
	e := fixture(t, files)
	var r report
	stepImports(e, &r)
	wantFailure(t, &r, "go/internal/logx/start_linux.go imports os/exec")
	if len(r.failures) != 1 {
		t.Errorf("got %d failures, want 1: %q", len(r.failures), r.failures)
	}

	e.partial = false // a listed file that starts none, and one that is not there
	r = report{}
	checkStarts(e, &r, "nestbox")
	wantFailure(t, &r, "go/internal/sysinfo/sysinfo_darwin.go", "take its line out")
	wantFailure(t, &r, "go/internal/plugin/selftest.go", "take its line out")
	wantNoFailureAbout(t, &r, "go/internal/proc/run.go")
}

// The table in the code and the one in the README are the same table.
func TestReadmeHoldsTheStartsOfTheCode(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := parseMarkedTable(string(b), startsStart, startsEnd)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range compareRowsOf("file", startRows(defaultStarts), readme) {
		t.Error(p)
	}
}
