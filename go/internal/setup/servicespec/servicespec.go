// Package servicespec says what the system service is made from on this host, and which
// hosts an install cannot see to it on.
package servicespec

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"strings"

	"nestbox/internal/layout"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/sysservice"
)

// Codes of a system service that install cannot see to on this host.
const (
	CodeUnknownRun = "unknown_run"
	CodeNoManager  = "no_service_manager"
)

// Of is what the system service definitions are made from: the link the
// system service starts, PATH and the names of the add-on or plugin installation from the installing environment, and the config
// folder and the data location when install was given them, so every nestbox
// process and service uses the same ones.
func Of(environ []string, lay layout.Layout, user string) sysservice.Spec {
	env := map[string]string{}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && v != "" && (k == "PATH" || k == layout.SystemServiceEnvVar || k == layout.UnraidPluginEnv) {
			env[k] = v
		}
	}
	if lay.ConfigDirFromEnv {
		env["CLAUDE_CONFIG_DIR"] = lay.ConfigDir
	}
	if v := lay.DataVar; v != "" {
		env[v] = filepath.Dir(lay.Data)
	}
	return sysservice.Spec{Exe: lay.Bin(), Env: env, User: user}
}

// SameApartFromPath reports whether two Specs differ in nothing but PATH.
func SameApartFromPath(a, b sysservice.Spec) bool {
	strip := func(env map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range env {
			if k != "PATH" {
				out[k] = v
			}
		}
		return out
	}
	return a.Exe == b.Exe && a.User == b.User && maps.Equal(strip(a.Env), strip(b.Env))
}

// UnknownRun is the stop where a later nestbox runs here in a way of its own, which
// this one would replace without knowing it. Records that cannot be read are for the
// check of the stored data to tell.
func UnknownRun(lay layout.Layout, reader int, version string) error {
	text, recorded, err := entryplace.Row(lay, reader, sysservice.SpecRow)
	if err != nil || !recorded {
		return nil
	}
	found, known := sysservice.KnownSpec(text)
	if known {
		return nil
	}
	return &outcome.Stop{Code: CodeUnknownRun, Detail: "the record of the system service: " + found,
		Text: fmt.Sprintf("nestbox runs here in a way that %s does not know (%s); nothing was changed. "+
			"Go back to the system service with the nestbox that is installed, or run 'nestbox uninstall', which keeps your data, and install then.",
			version, found)}
}

// ManagerAway is the stop where systemd does not answer the user.
func ManagerAway(ctx context.Context, p interface{ Reachable(context.Context) error }, user string) error {
	err := p.Reachable(ctx)
	if err == nil || ctx.Err() != nil {
		return nil
	}
	who := ""
	if user != "" {
		who = " as " + user
	}
	reason := strings.TrimRight(err.Error(), ". \n")
	return &outcome.Stop{Code: CodeNoManager, Detail: reason,
		Text: fmt.Sprintf("nestbox runs as a service of your account's systemd, which cannot be reached here (%s); nothing was changed. "+
			"A shell after su or sudo has no login session of its own: log in to this host%s and run nestbox install again.", reason, who)}
}
