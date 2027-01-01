package shellpath

import "testing"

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
		k := Of(c.shell, c.goos)
		if k.StartupFile != c.file || k.Line("$HOME/.local/bin") != c.line {
			t.Errorf("%s on %s: %q, %q", c.shell, c.goos, k.StartupFile, k.Line("$HOME/.local/bin"))
		}
	}
}
