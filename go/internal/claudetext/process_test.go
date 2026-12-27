package claudetext

import "testing"

func TestIsClaude(t *testing.T) {
	cases := []struct {
		exe  string
		args []string
		want bool
	}{
		{"/Users/a/.local/share/claude/versions/2.1.323", []string{"/Users/a/.local/share/claude/versions/2.1.323"}, true},
		{"/opt/homebrew/bin/claude", []string{"claude", "rc"}, true},
		{"/Users/a/Library/Application Support/nestbox/versions/claude/2.1.327/claude", nil, true},
		{"/usr/local/bin/node", []string{"node", "/usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js"}, true},
		{"/Users/a/.claude/remote/srv/abc/server", nil, true},
		{"/opt/homebrew/bin/node", []string{"node", "/app/node_modules/@anthropic-ai/claude-agent-sdk/cli.js", "--output-format", "stream-json"}, true},
		{"/opt/homebrew/bin/node", []string{"node", "--no-warnings", "/app/node_modules/@anthropic-ai/claude-agent-sdk/cli.js"}, true},
		{"/bin/sh", []string{"sh", "-c", "echo claude"}, false},
		{"/bin/zsh", []string{"-zsh"}, false},
		{"/Users/a/bin/claudette", []string{"claudette"}, false},
		{"", nil, false},
	}
	for _, c := range cases {
		if got := IsClaude(c.exe, c.args); got != c.want {
			t.Errorf("IsClaude(%q %q) = %v, want %v", c.exe, c.args, got, c.want)
		}
	}
}

func TestBackendID(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"claude", "--print", "--sdk-url", "https://x/cse_A1", "--session-id", "cse_A1"}, "cse_A1"},
		{[]string{"claude", "--session-id", "cse_fake0123abc_X", "--more"}, "cse_fake0123abc_X"},
		{[]string{"claude", "--session-id"}, ""},
		{[]string{"claude", "--session-id", "not an id"}, ""},
		{[]string{"claude", "--session-id=cse_A1"}, ""},
		{[]string{"claude", "remote-control", "--name", "m/f1"}, ""},
		{nil, ""},
	} {
		if got := BackendID(c.args); got != c.want {
			t.Errorf("BackendID(%q) = %q, want %q", c.args, got, c.want)
		}
	}
	if !ValidBackendID("cse_A1") || ValidBackendID("cse_") || ValidBackendID("x cse_A1") {
		t.Error("ValidBackendID")
	}
}
