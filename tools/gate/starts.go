package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Who starts programs. A program that nestbox runs and waits for is started with
// one function, the runner of the proc package (proc.Run); the files below start
// one another way, each for the reason given. The README of this tool holds the
// same table, and a test compares the two.

// startFile is a production file, by its path under go/, that imports os/exec or
// starts a program with os, syscall or unix. until, in words a reader of the
// repository understands, says what ends a line that stands only for now.
type startFile struct {
	path  string
	what  string
	until string
}

const (
	startsStart = "<!-- starts table -->"
	startsEnd   = "<!-- end starts table -->"
	onTheRunner = "until it uses the runner"
)

var defaultStarts = []startFile{
	{path: "internal/proc/run.go", what: "the runner itself"},
	{path: "internal/proc/pty.go", what: "a program on a pseudo-terminal, for the keeper's services"},
	{path: "internal/keeper/supervisor.go", what: "the services, which run on for days and which the keeper watches itself"},
	{path: "internal/keeper/keeper.go", what: "the warden, which runs beside the keeper"},
	{path: "internal/keeper/switch.go", what: "the keeper's next version, which takes its place in the same process"},
	{path: "internal/app/cli.go", what: "Claude Code for `nestbox claude`, which takes the command's place in the same process"},
	{path: "internal/claudecli/login.go", what: "`claude auth login`, a dialogue on a terminal of its own"},
	{path: "internal/sysservice/service.go", what: "a system command at the user's terminal, and a restart that ends its caller",
		until: "its commands without a terminal: " + onTheRunner},
	{path: "internal/claudecli/run.go", what: "the short commands of Claude Code", until: onTheRunner},
	{path: "internal/extension/run.go", what: "an extension's commands and items", until: onTheRunner},
	{path: "internal/extension/fetch.go", what: "git", until: onTheRunner},
	{path: "internal/extension/prepare.go", what: "the set-up of an extension's environment", until: onTheRunner},
	{path: "internal/keeper/switchchild.go", what: "`nestbox switch` of another version", until: onTheRunner},
	{path: "internal/switchlog/run.go", what: "`nestbox switch` of another version", until: onTheRunner},
	{path: "internal/plugin/selftest.go", what: "the plugin's self-test", until: onTheRunner},
	{path: "internal/versions/selfupdate/check.go", what: "`nestbox version` of a new version", until: onTheRunner},
	{path: "internal/sysinfo/sysinfo_darwin.go", what: "`vm_stat` and `ps`", until: onTheRunner},
}

// startPackages are the packages whose import alone counts.
var startPackages = set("os/exec", "golang.org/x/sys/execabs")

// startFuncs are the names of other packages with which a program is started: the
// functions, and the numbers of the system calls for syscall.Syscall and its kin.
var startFuncs = map[string]map[string]bool{
	"os":                    set("StartProcess"),
	"syscall":               set("Exec", "ForkExec", "StartProcess", "SYS_EXECVE", "SYS_EXECVEAT", "SYS_POSIX_SPAWN"),
	"golang.org/x/sys/unix": set("Exec", "SYS_EXECVE", "SYS_EXECVEAT", "SYS_POSIX_SPAWN"),
}

// startsPrograms says with what one Go file can start a program: its import of
// one of startPackages, or its first use of a name of startFuncs, called or taken
// as a value; "" when it has neither. A dot import of a package that has such a
// name counts as its use.
func startsPrograms(name string, src []byte) (string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	local := map[string]string{} // import name in this file -> package path
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if startPackages[path] {
			return "imports " + path, nil
		}
		if startFuncs[path] == nil {
			continue
		}
		n := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			n = imp.Name.Name
		}
		if n == "." {
			return fmt.Sprintf("has a dot import of %s", path), nil
		}
		local[n] = path
	}
	how := ""
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || how != "" {
			return how == ""
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			if path, ok := local[id.Name]; ok && startFuncs[path][sel.Sel.Name] {
				how = fmt.Sprintf("uses %s.%s", id.Name, sel.Sel.Name)
			}
		}
		return true
	})
	return how, nil
}

// programStarts reads the production files of the module (testdata, hidden
// folders and test files aside, and the test support, which only tests import)
// and returns those that can start a program, by their path under go/, each with
// how.
func programStarts(e *env, module string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(e.goDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != e.goDir && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		in, err := filepath.Rel(e.goDir, path)
		if err != nil {
			return err
		}
		in = filepath.ToSlash(in)
		if i := strings.LastIndex(in, "/"); i > 0 && classify(module, module+"/"+in[:i]).kind == kindTestSupport {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		how, err := startsPrograms(in, src)
		if how != "" {
			out[in] = how
		}
		return err
	})
	return out, err
}

// startProblems compares the files that can start a program with the table: one
// that is not listed, and, in a whole tree, a line whose file does so no more.
func startProblems(table []startFile, found map[string]string, whole bool) []string {
	var out []string
	listed := map[string]bool{}
	for _, s := range table {
		if listed[s.path] {
			out = append(out, fmt.Sprintf("go/%s stands twice in the table of tools/gate/starts.go", s.path))
		}
		listed[s.path] = true
		if whole && found[s.path] == "" {
			out = append(out, fmt.Sprintf("go/%s starts no program any more, or is not there; take its line out of tools/gate/starts.go and of the README", s.path))
		}
	}
	for _, path := range slices.Sorted(maps.Keys(found)) {
		if !listed[path] {
			out = append(out, fmt.Sprintf("go/%s %s; a program is started with proc.Run, or the file is listed with its reason in tools/gate/starts.go", path, found[path]))
		}
	}
	return out
}

// startRows renders the table as the README holds it.
func startRows(table []startFile) [][]string {
	var out [][]string
	for _, s := range table {
		out = append(out, []string{"`" + s.path + "`", s.what, s.until})
	}
	return out
}

// checkStarts is the part of the imports step on who starts programs.
func checkStarts(e *env, r *report, module string) {
	found, err := programStarts(e, module)
	if err != nil {
		r.fail("%v", err)
		return
	}
	for _, p := range startProblems(defaultStarts, found, !e.partial) {
		r.fail("%s", p)
	}
	left := 0
	for _, s := range defaultStarts {
		if s.until != "" {
			left++
		}
	}
	r.note("%d files start programs beside the runner; %d of them until they use it", max(len(found)-1, 0), left)
}
