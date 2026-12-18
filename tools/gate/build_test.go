package main

import "testing"

func TestBuildPassesOnACleanModule(t *testing.T) {
	t.Parallel()
	e := fixture(t, map[string]string{
		"go/go.mod":  fixtureGoMod,
		"go/main.go": "package main\n\nfunc main() {}\n",
	})
	var r report
	stepBuild(e, &r)
	wantNoFailures(t, &r)
}

func TestBuildFailsOnFormatVetAndCompileErrors(t *testing.T) {
	t.Parallel()
	e := fixture(t, map[string]string{
		"go/go.mod":  fixtureGoMod,
		"go/main.go": "package main\n\nfunc main()   {}\n",
		// vet: a format verb with no argument.
		"go/internal/a/a.go": "package a\n\nimport \"fmt\"\n\nfunc F() { fmt.Printf(\"%d\\n\") }\n",
		// compiles on darwin only, so the linux builds fail.
		"go/internal/b/b_darwin.go": "package b\n\nconst X = 1\n",
		"go/internal/b/b.go":        "package b\n\nvar Y = X\n",
	})
	var r report
	stepBuild(e, &r)
	wantFailure(t, &r, "main.go is not formatted")
	wantFailure(t, &r, "go vet for darwin")
	wantFailure(t, &r, "go build for linux/amd64")
	wantFailure(t, &r, "go build for linux/arm64")
}
