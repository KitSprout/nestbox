package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

func TestTheShortcutLinksToTheExecutableLinkAndSaysHowToRunItWhenItsFolderIsOffPath(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.Environ = []string{"PATH=/usr/bin:/bin"}
	m.mustRun()
	if link, err := os.Readlink(m.lay.Shortcut()); err != nil || link != m.lay.Bin() {
		t.Fatalf("shortcut -> %q, %v", link, err)
	}
	contains(t, m.warn.String(), `export PATH="$HOME/.local/bin:$PATH"`)
	contains(t, m.warn.String(), "Next: ~/.local/bin/nestbox add <path>\n")
	if fsx.ShortcutState(m.lay.Shortcut(), m.lay.Bin()) != fsx.ShortcutOurs {
		t.Error("the shortcut is not ours")
	}
}

func TestNothingIsSaidOfPathAndNoShellIsRunWhenTheShortcutFolderIsOnPath(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.Environ = []string{"PATH=/usr/bin:" + filepath.Join(m.home, ".local", "bin"), "SHELL=/bin/bash"}
	asked := 0
	m.cfg.TerminalLookPath = func(context.Context, string, []string, string) (string, error) {
		asked++
		return "", nil
	}
	m.mustRun()
	got := m.out.String() + m.warn.String()
	for _, not := range []string{"PATH", "\n\n", ".local/bin"} {
		if strings.Contains(got, not) {
			t.Errorf("the output has %q:\n%s", not, got)
		}
	}
	contains(t, got, "Next: nestbox add <path>\n")
	if asked != 0 {
		t.Errorf("the shell was asked %d times", asked)
	}
}

// pathHint runs a first install with the link's folder off PATH, with shell as
// $SHELL ("": none) and a new terminal of it finding found, and returns what
// install printed after its result line and the shell it asked.
func pathHint(t *testing.T, shell, found string, err error) (hint, asked string) {
	t.Helper()
	m := newHost(t, layout.Linux)
	m.cfg.Environ = []string{"PATH=/usr/bin:/bin", "HOME=" + m.home}
	if shell != "" {
		m.cfg.Environ = append(m.cfg.Environ, "SHELL="+shell)
	}
	m.cfg.TerminalLookPath = func(ctx context.Context, sh string, env []string, name string) (string, error) {
		asked = sh
		if name != "nestbox" || !slices.Contains(env, "PATH=/usr/bin:/bin") {
			t.Errorf("asked for %q with %v", name, env)
		}
		if dl, ok := ctx.Deadline(); !ok || dl.Sub(m.clk.Now()) != terminalLookTimeout {
			t.Errorf("the shell's time limit is %v, %v", dl.Sub(m.clk.Now()), ok)
		}
		return strings.ReplaceAll(found, "<link>", m.lay.Shortcut()), err
	}
	m.mustRun()
	return strings.ReplaceAll(m.warn.String(), m.home, "~"), asked
}

// On Linux a desktop's new terminal keeps the PATH of the desktop's log-in,
// so the hint says to log in again; on macOS (the everyday expected output)
// a new terminal is a login shell.
func TestAFolderOffPathThatANewLoginFindsSaysToLogInAgainOnLinux(t *testing.T) {
	t.Parallel()
	hint, asked := pathHint(t, "/bin/bash", "<link>", nil)
	if asked != "/bin/bash" {
		t.Errorf("the shell asked was %q", asked)
	}
	const want = "\nLog in again to run nestbox by name, or in this terminal run:\n" +
		"  export PATH=\"$HOME/.local/bin:$PATH\"\n" +
		"Next: ~/.local/bin/nestbox add <path>\n"
	if !strings.HasSuffix(hint, want) {
		t.Errorf("the hint is\n%s\nwant it to end\n%s", hint, want)
	}
}

// offPathBlock is the hint when a new terminal would not find nestbox either.
func offPathBlock(file, line string) string {
	return "\n~/.local/bin is not on PATH. To run nestbox by name, add this line to " + file + ":\n" +
		"  " + line + "\n" +
		"Or run it as ~/.local/bin/nestbox.\n" +
		"Next: ~/.local/bin/nestbox add <path>\n"
}

// offPathCase runs install with the folder off PATH and checks the shell
// asked and the hint's end.
func offPathCase(t *testing.T, shell, found string, err error, want, wantAsked string) {
	t.Helper()
	hint, asked := pathHint(t, shell, found, err)
	if asked != wantAsked {
		t.Errorf("the shell asked was %q", asked)
	}
	if !strings.HasSuffix(hint, want) {
		t.Errorf("the hint is\n%s\nwant it to end\n%s", hint, want)
	}
}

func TestAFolderOffPathInANewTerminalTooNamesTheShellsStartupFile(t *testing.T) {
	t.Parallel()
	offPathCase(t, "/bin/zsh", "", errors.New("exit status 1"),
		offPathBlock("~/.zshrc", `export PATH="$HOME/.local/bin:$PATH"`), "/bin/zsh")
}

func TestAnotherNestboxANewTerminalFindsIsNotTheLink(t *testing.T) {
	t.Parallel()
	offPathCase(t, "/usr/bin/fish", "/opt/other/nestbox", nil,
		offPathBlock("~/.config/fish/config.fish", "set -gx PATH $HOME/.local/bin $PATH"), "/usr/bin/fish")
}

func TestWithoutSHELLTheShIsAskedAndNoAnswerInTimeCountsAsNotFound(t *testing.T) {
	t.Parallel()
	offPathCase(t, "", "", context.DeadlineExceeded,
		offPathBlock("~/.profile", `export PATH="$HOME/.local/bin:$PATH"`), "/bin/sh")
}

func TestEachKindOfShellHasItsStartupFileAndPathLine(t *testing.T) {
	t.Parallel()
	export := `export PATH="$HOME/.local/bin:$PATH"`
	for _, c := range []struct{ shell, goos, file, line string }{
		{"/bin/zsh", "darwin", "~/.zshrc", export},
		{"/usr/bin/zsh", "linux", "~/.zshrc", export},
		{"/bin/bash", "linux", "~/.bashrc", export},
		{"/opt/homebrew/bin/bash", "darwin", "~/.bash_profile", export},
		{"/usr/bin/fish", "linux", "~/.config/fish/config.fish", "set -gx PATH $HOME/.local/bin $PATH"},
		{"/bin/sh", "linux", "~/.profile", export},
		{"/usr/bin/dash", "linux", "~/.profile", export},
		{"-ksh", "linux", "~/.profile", export},
		{"/bin/tcsh", "darwin", "your shell's startup file", export},
	} {
		k := shellOf(c.shell, c.goos)
		if k.startupFile != c.file || k.pathLine("$HOME/.local/bin") != c.line {
			t.Errorf("%s on %s: %q, %q", c.shell, c.goos, k.startupFile, k.pathLine("$HOME/.local/bin"))
		}
	}
}

func TestAnExistingFileOfTheShortcutNameIsNeverOverwritten(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if err := os.MkdirAll(filepath.Dir(m.lay.Shortcut()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.lay.Shortcut(), []byte("the user's own nestbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if b, _ := os.ReadFile(m.lay.Shortcut()); string(b) != "the user's own nestbox" {
		t.Errorf("the file was changed: %q", b)
	}
	contains(t, m.warn.String(), "is another file")
	if fsx.ShortcutState(m.lay.Shortcut(), m.lay.Bin()) != fsx.ShortcutTaken {
		t.Error("the state is not taken")
	}
}

func TestAnotherLinkOfTheShortcutNameIsLeftAlone(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if err := os.MkdirAll(filepath.Dir(m.lay.Shortcut()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/somewhere/else", m.lay.Shortcut()); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if link, _ := os.Readlink(m.lay.Shortcut()); link != "/somewhere/else" {
		t.Errorf("the link was changed: %q", link)
	}
}
