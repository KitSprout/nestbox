package main

import (
	"os"
	"testing"
)

var testSwitchPoints = []switchPoint{
	{"start at boot", "sysservice.starterOf", []string{"sysservice/"}, nil, []string{"LaunchAgents"}},
	{"the reminder", "login.Module.remindedBy", []string{"login/decls.go", "login/reminder.go"}, []string{"login.codeExpiring"}, nil},
}

func switchPointTree(more map[string]string) map[string]string {
	files := map[string]string{
		"go/go.mod": fixtureGoMod,
		"go/internal/sysservice/service.go": `package sysservice

func starterOf() string { return "" }

func New() string { return starterOf() + "Library/LaunchAgents/x" }
`,
		"go/internal/login/decls.go": "package login\n\nvar codeExpiring = 1\n\nvar all = []int{codeExpiring}\n",
		"go/internal/login/reminder.go": `package login

type Module struct{}

func (m *Module) remindedBy() string { return "" }

func (m *Module) remind() int {
	if m.remindedBy() != "" {
		return 0
	}
	return codeExpiring
}
`,
	}
	for name, text := range more {
		files[name] = text
	}
	return files
}

func TestAPartThatClaudeCodeMayTakeOverIsDoneInItsOnePlaceAlone(t *testing.T) {
	for name, c := range map[string]struct {
		more map[string]string
		want []string // of the one problem; none: none
	}{
		"as it is": {nil, nil},
		"the event in another file": {map[string]string{"go/internal/login/renew.go": "package login\n\nfunc renew() int { return codeExpiring }\n"},
			[]string{"login/renew.go:3:", "login.codeExpiring", "login.Module.remindedBy"}},
		"a definition written elsewhere": {map[string]string{"go/internal/setup/setup.go": "package setup\n\nfunc path(home string) string { return home + \"/Library/LaunchAgents\" }\n"},
			[]string{"setup/setup.go:3:", "LaunchAgents", "sysservice.starterOf"}},
		"another of that name": {map[string]string{"go/internal/setup/setup.go": "package setup\n\nfunc f() int { codeExpiring := 2; return codeExpiring }\n"}, nil},
		"nobody asks who does it": {map[string]string{"go/internal/login/reminder.go": "package login\n\nfunc remind() int { return codeExpiring }\n"},
			[]string{"login.Module.remindedBy is used nowhere"}},
		"a text that is gone": {map[string]string{"go/internal/sysservice/service.go": "package sysservice\n\nfunc starterOf() string { return \"\" }\n\nvar by = starterOf()\n"},
			[]string{"LaunchAgents is used nowhere"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := fixture(t, switchPointTree(c.more))
			tm, err := loadTyped(e)
			if err != nil {
				t.Fatal(err)
			}
			e.partial = false
			p := checkSwitchPoints(e, tm, testSwitchPoints)
			if c.want == nil && len(p) != 0 || c.want != nil && (len(p) != 1 || !hasProblem(p, c.want...)) {
				t.Errorf("problems %q, want one with %q", p, c.want)
			}
		})
	}
}

// The table in the code and the one in the README are the same table.
func TestReadmeHoldsTheSwitchPoints(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := parseMarkedTable(string(b), switchPointsStart, switchPointsEnd)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range compareRowsOf("switch point", switchPointRows(defaultSwitchPoints), readme) {
		t.Error(p)
	}
}
