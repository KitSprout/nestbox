package textfmt

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// What is shown as typed is read back by a shell as the path it stands for.
func TestAPathIsTypedAsAShellReadsIt(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, p := range []string{"/a/b", "/a b/c", "~/Library/Application Support/nestbox", "/it's", `/say "x"`, `/back\slash`, "/a$HOME", "/`id`",
		"/Disk [1]", "/Disk #1", "/what?", "/100%", "/a;b&c|d<e>f", "/(x) {y,z}", "/wow!", "/two\nlines", "/tab\there", "/~x", "~/", "", "/\u00e9\u6587", "/e\u0301", "/a=b*"} {
		want := p
		if len(p) > 1 && p[:2] == "~/" {
			want = home + p[1:]
		}
		cmd := exec.Command("/bin/sh", "-c", "printf %s "+ShellPath(p))
		cmd.Dir, cmd.Env = t.TempDir(), append(os.Environ(), "HOME="+home)
		if got, err := cmd.Output(); err != nil || string(got) != want {
			t.Errorf("%q is typed as %s, read as %q: %v", p, ShellPath(p), got, err)
		}
	}
	if got := ShellPath("~/Library/Application Support/nestbox"); got != `~/Library/Application\ Support/nestbox` {
		t.Error(got)
	}
	if got := ShellPath(filepath.Join("/a", "b-1.2")); got != "/a/b-1.2" {
		t.Error(got)
	}
}
