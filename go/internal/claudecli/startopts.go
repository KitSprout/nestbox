package claudecli

import (
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/claudetext"
)

// Start options of a service that begins without a session. KeepEnvironment
// is what lets its later sessions outlive the service: with NoFirstSession
// alone Claude Code archives them, and drops the folder's environment,
// whenever the service stops. So nestbox passes both or neither.
const (
	NoFirstSession  = "--no-create-session-in-dir"
	KeepEnvironment = claudetext.KeepEnvironment
)

// ownFlags are the service options nestbox sets itself, each with where the
// user sets it instead. extra_flags never carries one: a check refuses it,
// and the command line drops it as well, so a stray --settings cannot replace
// the settings file nestbox keeps.
var ownFlags = map[string]string{
	"--name":                               "the folder's short name and host_name",
	"--remote-control-session-name-prefix": "the folder's short name and host_name",
	"--settings":                           "settings claude-set for a Claude Code setting, or protect.files",
	"--debug-file":                         "log.debug",
	"--permission-mode":                    "%s.permission_mode",
	"--dangerously-skip-permissions":       "%s.permission_mode set to bypassPermissions",
	"--allow-dangerously-skip-permissions": "%s.permission_mode set to bypassPermissions",
	"--capacity":                           "%s.capacity",
	"--spawn":                              "%s.spawn",
	"--session-id":                         "nothing: a service is not started on one session",
	"--continue":                           "nothing: a service is not started on one session",
	"-c":                                   "nothing: a service is not started on one session",
	"--create-session-in-dir":              "%s.create_session",
	"--no-create-session-in-dir":           "%s.create_session",
	KeepEnvironment:                        "%s.create_session",
}

// IsOwnFlag reports whether name is a service option nestbox sets itself.
func IsOwnFlag(name string) bool {
	_, own := ownFlags[name]
	return own
}

// OwnFlags lists, as sentences, the options in flags that nestbox sets
// itself, each naming the setting to use; entry says the flags are the
// entry's (its settings are entry.<name>, a folder's folder.<name>).
func OwnFlags(flags []string, entry bool) []string {
	scope := "folder"
	if entry {
		scope = "entry"
	}
	var out []string
	for _, f := range flags {
		name, _, _ := strings.Cut(f, "=")
		use, own := ownFlags[name]
		if !own {
			continue
		}
		if strings.Contains(use, "%s") {
			use = fmt.Sprintf(use, scope)
		}
		out = append(out, fmt.Sprintf("%s is set by nestbox; use %s", name, use))
	}
	return out
}

// StartOptions are a service's start options as a change would set them.
type StartOptions struct {
	Entry      bool
	Mode       string // "" when unset
	ExtraFlags []string
}

// CheckStartOptions returns what is wrong with start options before they are
// applied: an option nestbox sets itself, an option in the blacklist, an
// option the Claude Code version's remote-control help does not define, a
// mode its help does not list. help is nil when the version's help is not
// at hand; then only the first two are checked. Claude Code setting values
// are not judged here.
func CheckStartOptions(o StartOptions, blacklist []string, help *claudetext.Help) []string {
	out := OwnFlags(o.ExtraFlags, o.Entry)
	for _, f := range o.ExtraFlags {
		name, _, _ := strings.Cut(f, "=")
		if !strings.HasPrefix(name, "-") {
			continue
		}
		if _, own := ownFlags[name]; own {
			continue
		}
		switch {
		case slices.Contains(blacklist, name):
			out = append(out, fmt.Sprintf("%s is in blacklist.flags, so nestbox never passes it", name))
		case help != nil && !help.Has(name):
			out = append(out, fmt.Sprintf("this Claude Code version's remote-control does not accept %s", name))
		}
	}
	if help != nil && o.Mode != "" && len(help.PermissionModes) > 0 && !slices.Contains(help.PermissionModes, o.Mode) {
		out = append(out, fmt.Sprintf("%s is not a permission mode of this Claude Code version (%s)", o.Mode,
			strings.Join(help.PermissionModes, ", ")))
	}
	return out
}
