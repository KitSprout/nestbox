package claudecmd

import (
	"slices"
	"strings"
	"testing"
)

// shaped writes an id made by the command as <id>.
func shaped(p claudePlan, made bool) string {
	s := strings.Join(p.args, " ")
	if made {
		s = strings.ReplaceAll(s, p.session, "<id>")
	}
	return s
}

func TestWhatNestboxClaudeAddsToTheArguments(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in, want string
		listed   bool
		session  string // "<id>" for one the command made
	}{
		{"", "--remote-control --session-id <id>", true, "<id>"},
		{"fix it", "--remote-control --session-id <id> fix it", true, "<id>"},
		{"--model opus", "--remote-control --session-id <id> --model opus", true, "<id>"},
		{"-- mcp", "--remote-control --session-id <id> -- mcp", true, "<id>"},
		{"--continue", "--continue --remote-control", true, ""},
		{"-c hello", "-c hello --remote-control", true, ""},
		{"--resume 1234", "--resume 1234 --remote-control", true, ""},
		{"-r 1234 -- go on", "-r 1234 --remote-control -- go on", true, ""},
		{"--resume=1234 --fork-session", "--resume=1234 --fork-session --remote-control", true, ""},
		{"--from-pr 12", "--from-pr 12 --remote-control", true, ""},
		{"--session-id abc hi", "--session-id abc hi --remote-control", true, "abc"},
		{"--session-id=abc", "--session-id=abc --remote-control", true, "abc"},
		{"--remote-control desk", "--session-id <id> --remote-control desk", true, "<id>"},
		{"--remote-control=desk -c", "--remote-control=desk -c", true, ""},
		{"-p hi", "-p hi", false, ""},
		{"hi --print", "hi --print", false, ""},
		{"-cp hi", "-cp hi", false, ""},
		{"--version", "--version", false, ""},
		{"--help", "--help", false, ""},
		{"--bg do it", "--bg do it", false, ""},
		{"mcp list", "mcp list", false, ""},
		{"doctor", "doctor", false, ""},
		{"daemon status", "daemon status", false, ""},
		{"--rc desk", "--session-id <id> --rc desk", true, "<id>"},
		{"--remote fix", "--remote fix", false, ""},
		{"-r1234 hi", "-r1234 hi --remote-control", true, ""},
	} {
		p := planClaude(strings.Fields(c.in), nil, true, true)
		made := c.session == "<id>"
		if made && len(p.session) != 36 || !made && p.session != c.session {
			t.Errorf("%q: session %q, want %q", c.in, p.session, c.session)
		}
		if got := shaped(p, made); got != c.want || p.listed != c.listed {
			t.Errorf("%q: %q listed %v; want %q %v", c.in, got, p.listed, c.want, c.listed)
		}
	}
	if p := planClaude([]string{"-c"}, nil, false, true); !slices.Equal(p.args, []string{"-c"}) || !p.listed {
		t.Errorf("remote control off: %+v", p)
	}
	if p := planClaude([]string{"hi"}, nil, true, false); !slices.Equal(p.args, []string{"hi"}) || p.listed {
		t.Errorf("no terminal: %+v", p)
	}
}

// The names the warden read in the help count beside the built-in ones.
func TestACommandOfClaudeCodesOwnOpensNoSession(t *testing.T) {
	t.Parallel()
	odd := []string{"frob"}
	for _, c := range []struct {
		in      string
		warden  []string
		command bool
	}{
		{"frob it", odd, true},
		{"--model opus frob", odd, false},
		{"frob it", nil, false},
		{"--model opus frob", nil, false},
		{"-c mcp list", nil, true},
		{"--verbose workspace-trust --json", nil, true},
		{"mcp list", odd, true},
		{"doctor", odd, true},
		{"fix the mcp", nil, false},
		{"fix the frob", odd, false},
		{"stop 12", nil, true},
		{"--model opus stop", nil, false},
	} {
		in := strings.Fields(c.in)
		p := planClaude(in, c.warden, true, true)
		if c.command && (!slices.Equal(p.args, in) || p.listed) || !c.command && (!p.listed || !slices.Contains(p.args, "--remote-control")) {
			t.Errorf("%q with %q: %q listed %v", c.in, c.warden, p.args, p.listed)
		}
	}
}
