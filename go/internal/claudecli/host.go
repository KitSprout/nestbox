package claudecli

import (
	"os"
	"strings"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// OfHost is New with the environment of this process, the config folder named
// as install named it.
func OfHost(l layout.Layout, exe string, clk clock.Clock, log *logx.Logger) (*CLI, error) {
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") {
			env = append(env, e)
		}
	}
	if l.ConfigDirFromEnv {
		env = append(env, "CLAUDE_CONFIG_DIR="+l.ConfigDir)
	}
	return New(exe, env, clk, log)
}
