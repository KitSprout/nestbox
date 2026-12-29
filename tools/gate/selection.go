package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// selection is what gate auto tests: packages without race, packages with
// race, and whether the gate's own tests run.
type selection struct {
	plain []string
	race  []string
	gate  bool
	why   string
}

// selectTests chooses the tests for a change, from the changed files
// (relative to the repository root at root) and the program's packages:
//   - go.mod or go.sum changed: every package, with race, and the gate's own
//     tests, since the race run names packages of a dependency;
//   - only test files changed: their packages, with race; a file under a
//     package's testdata counts as a test file of that package, and any other
//     file under go/ (an embedded file, say) as a file of the package of the
//     nearest folder above it;
//   - otherwise the changed packages and every package whose code or tests
//     depend on them; race on the changed packages, and on the core's packages
//     too when the core or a foundation package changed;
//   - the gate's own files changed, or ci.yml, which its tests read: the
//     gate's own tests.
func selectTests(module, root string, pkgs map[string]*listedPackage, changed []string) *selection {
	sel := &selection{}
	byDir := map[string]string{}
	for path, p := range pkgs {
		byDir[p.Dir] = path
	}
	var reasons []string
	var nonTest, tests []string
	everything := ""
	for _, f := range changed {
		switch {
		case strings.HasPrefix(f, "tools/gate/"), f == ".github/workflows/ci.yml":
			sel.gate = true
		case f == "go/go.mod" || f == "go/go.sum":
			everything, sel.gate = f, true
		case strings.HasPrefix(f, "go/") && strings.HasSuffix(f, ".go") && !inTestdata(f):
			path, ok := byDir[filepath.Join(root, filepath.Dir(f))]
			if !ok {
				reasons = append(reasons, f+" is in no package now")
				continue
			}
			if strings.HasSuffix(f, "_test.go") {
				tests = append(tests, path)
			} else {
				nonTest = append(nonTest, path)
			}
		case strings.HasPrefix(f, "go/"):
			// Any other file, such as testdata or an embedded file, belongs
			// to the package of the nearest folder above it; testdata is
			// read only by that package's tests.
			path, ok := nearestPackage(byDir, root, f)
			if !ok {
				reasons = append(reasons, f+" is in no package now")
				continue
			}
			if inTestdata(f) {
				tests = append(tests, path)
			} else {
				nonTest = append(nonTest, path)
			}
		}
	}
	if everything != "" {
		sel.plain, sel.race = []string{"./..."}, []string{"./..."}
		sel.why = everything + " changed: every package, and the gate's own tests"
		return sel
	}
	plain, race := set(), set()
	changedPkgs := set(nonTest...)
	for _, p := range tests {
		plain[p], race[p] = true, true
	}
	for p := range changedPkgs {
		plain[p], race[p] = true, true
	}
	coreOrFoundation := false
	for p := range changedPkgs {
		k := classify(module, p).kind
		coreOrFoundation = coreOrFoundation || k == kindCore || k == kindFoundation
	}
	if len(changedPkgs) > 0 {
		for path, p := range pkgs {
			if dependsOn(p, pkgs, changedPkgs) {
				plain[path] = true
			}
		}
		if coreOrFoundation {
			for path := range pkgs {
				if classify(module, path).kind == kindCore {
					plain[path], race[path] = true, true
				}
			}
			reasons = append(reasons, "the core or a foundation package changed: the core's packages with race")
		}
		reasons = append([]string{fmt.Sprintf("%d changed packages and their importers; race on the changed ones", len(changedPkgs))}, reasons...)
	} else if len(tests) > 0 {
		reasons = append([]string{"only test files changed: their packages"}, reasons...)
	}
	if sel.gate {
		reasons = append(reasons, "the gate changed: its own tests")
	}
	sel.plain, sel.race = sortedKeysOrNil(plain), sortedKeysOrNil(race)
	if len(reasons) == 0 {
		reasons = []string{"no file of the program or the gate changed"}
	}
	sel.why = strings.Join(reasons, "; ")
	return sel
}

// inTestdata reports whether the repository path f is inside a testdata
// folder.
func inTestdata(f string) bool {
	return strings.Contains("/"+filepath.ToSlash(filepath.Dir(f))+"/", "/testdata/")
}

// nearestPackage returns the package of the nearest folder above the
// repository path f that holds one, up to the program's module folder.
func nearestPackage(byDir map[string]string, root, f string) (string, bool) {
	top := filepath.Join(root, "go")
	for dir := filepath.Join(root, filepath.Dir(f)); ; dir = filepath.Dir(dir) {
		if path, ok := byDir[dir]; ok {
			return path, true
		}
		if dir == top || !strings.HasPrefix(dir, top) {
			return "", false
		}
	}
}

// dependsOn reports whether p's code, or its tests' imports and their code,
// depend on any of the changed packages.
func dependsOn(p *listedPackage, pkgs map[string]*listedPackage, changed map[string]bool) bool {
	for _, d := range p.Deps {
		if changed[d] {
			return true
		}
	}
	for _, imp := range append(append([]string{}, p.TestImports...), p.XTestImports...) {
		if changed[imp] {
			return true
		}
		if q := pkgs[imp]; q != nil {
			for _, d := range q.Deps {
				if changed[d] {
					return true
				}
			}
		}
	}
	return false
}

func sortedKeysOrNil(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := sortedKeys(m)
	sort.Strings(out)
	return out
}

// defaultBase is the branch a change is compared with: main, or origin/main in
// a clone without a local main.
func defaultBase(e *env) string {
	if _, err := e.command(e.root, nil, "git", "rev-parse", "--verify", "--quiet", "main^{commit}"); err != nil {
		return "origin/main"
	}
	return "main"
}

// selectForChange reads the files changed since the merge base of HEAD and
// base, committed or not, and selects the tests for them.
func selectForChange(e *env, base string) (*selection, error) {
	mb, err := e.command(e.root, nil, "git", "merge-base", base, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("git merge-base %s HEAD: %v%s", base, err, lastLines(mb, 5))
	}
	diff, err := e.command(e.root, nil, "git", "diff", "--name-only", "--no-renames", strings.TrimSpace(mb))
	if err != nil {
		return nil, fmt.Errorf("git diff: %v%s", err, lastLines(diff, 5))
	}
	untracked, err := e.command(e.root, nil, "git", "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %v%s", err, lastLines(untracked, 5))
	}
	module, pkgs, err := loadPackages(e)
	if err != nil {
		return nil, err
	}
	changed := append(strings.Fields(diff), strings.Fields(untracked)...)
	sel := selectTests(module, e.root, pkgs, changed)
	sel.why = fmt.Sprintf("%d files changed since %s; %s", len(changed), base, sel.why)
	return sel, nil
}
