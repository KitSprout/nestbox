package claudecli

import (
	"fmt"
	"slices"
	"strings"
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
	"--session-id":                         "nothing: nestbox keeps one pre-created session per service",
	"--continue":                           "nothing: nestbox keeps one pre-created session per service",
	"-c":                                   "nothing: nestbox keeps one pre-created session per service",
	"--create-session-in-dir":              firstSession,
	"--no-create-session-in-dir":           firstSession,
	"--keep-environment":                   firstSession,
}

// firstSession is where the options for a service's first session are set: a
// folder's service always has one.
const firstSession = "nothing: nestbox keeps one pre-created session per service"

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
		if entry && use == firstSession {
			use = "entry.create_session"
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
func CheckStartOptions(o StartOptions, blacklist []string, help *Help) []string {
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
