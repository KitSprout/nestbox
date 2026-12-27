package manifest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/coretest/extdir"
)

func TestTheEnvironmentIsRead(t *testing.T) {
	m, err := Parse([]byte(extdir.WithEnv(`[{"name": "uv", "needs": ["uv"], "setup": ["uv", "sync"], "path": [".venv/bin"]}, {"name": "plain"}]`)), "0.3.0")
	if err != nil || len(m.Environment) != 2 || m.Env("uv").Path[0] != ".venv/bin" || m.Env("plain").Setup != nil {
		t.Fatalf("%+v %v", m, err)
	}
	for _, c := range []struct{ env, want string }{
		{`[]`, "environment must hold at least one entry"},
		{`{}`, "environment must be a list"},
		{`[{"name": "uv", "lock": "x"}]`, `environment entry "uv": the field "lock" is not known`},
		{`[{"name": "uv"}, {"name": "uv"}]`, `environment entry "uv" is there twice`},
		{`[{"needs": ["uv"]}]`, "environment entry 1 needs a name"},
		{`[{"name": "uv", "setup": []}]`, `setup of environment entry "uv" must name a program`},
		{`[{"name": "uv", "path": ["../bin"]}]`, `"../bin" is not a folder inside the extension's`},
		{`[{"name": "uv", "path": ["/usr/bin"]}]`, `"/usr/bin" is not a folder inside the extension's`},
		{`[{"name": "uv", "needs": ["a/b"]}]`, `"a/b" is not a program's name`},
	} {
		if _, err := Parse([]byte(extdir.WithEnv(c.env)), "0.3.0"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.env, err)
		}
	}
}

// host has only the programs named in PATH.
func host(programs ...string) Host {
	return Host{Version: "0.3.0", Platform: "linux", LookPath: func(name string) (string, error) {
		if slices.Contains(programs, name) {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}}
}

func TestTheEntryTriedFirstIsCheckedBeforeAnInstall(t *testing.T) {
	for _, c := range []struct {
		env, programs, want, problem string
	}{
		// Its programs missing, an entry is passed over.
		{`[{"name": "uv", "needs": ["uv"], "setup": ["uv"]}, {"name": "pip", "needs": ["python3"], "setup": ["x"]}]`, "python3", "pip", ""},
		// With a setup, the targets wait for it.
		{`[{"name": "made", "setup": ["sh"]}]`, "", "made", ""},
		// Without one, a target is looked for in its path, then in PATH.
		{`[{"name": "here", "path": ["bin"]}]`, "", "here", ""},
		{`[{"name": "nowhere", "path": ["lib"]}, {"name": "here", "path": ["bin"]}]`, "", "here", ""},
		{`[{"name": "plain"}]`, "tool", "plain", ""},
		{`[{"name": "plain"}]`, "", "", `no environment can be prepared: plain: the program "tool" is not in PATH`},
		{`[{"name": "uv", "needs": ["uv"]}]`, "", "", `no environment can be prepared: uv: needs the program "uv", which is not in PATH`},
	} {
		r := Check(extdir.Dir(t, File, c.env), host(strings.Fields(c.programs)...))
		got := ""
		if r.Environment != nil {
			got = r.Environment.Name
		}
		if got != c.want || strings.Join(r.Problems, "; ") != c.problem {
			t.Errorf("%s: %q %v", c.env, got, r.Problems)
		}
	}
}
