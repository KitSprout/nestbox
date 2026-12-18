package claudecli

// Feature is a Claude Code behaviour nestbox relies on that arrived with a
// known version. A service uses it only while its version has it; below, the
// older way holds.
type Feature int

// The features nestbox keys on, in the order they arrived.
const (
	// ServiceSettingsFile: the service settings file passed with --settings;
	// below it no service starts (it is the minimum version).
	ServiceSettingsFile Feature = iota
	// SameComputer: a restarted service registers as the same computer for
	// 30 days.
	SameComputer
	// ExitCodes: exit code 4 (the service stopped by itself) and 69 (it
	// cannot register).
	ExitCodes
	// ChildLogs: session copies under the home folder's
	// .claude/child-logs/.
	ChildLogs
	// InterruptHook: the Interrupt hook ends a turn.
	InterruptHook
	// SessionTitle: sessionTitle from SessionStart and the first
	// UserPromptSubmit.
	SessionTitle
	// StopsOnAccountChange: Remote Control stops when the host signs in to
	// another account.
	StopsOnAccountChange
)

var features = [...]Version{
	ServiceSettingsFile:  {2, 1, 321},
	SameComputer:         {2, 1, 323},
	ExitCodes:            {2, 1, 325},
	ChildLogs:            {2, 1, 332},
	InterruptHook:        {2, 1, 335},
	SessionTitle:         {2, 1, 336},
	StopsOnAccountChange: {2, 1, 340},
}

func (f Feature) known() bool { return f >= 0 && int(f) < len(features) }

// Since is the first version that has f; the zero version for an unknown
// feature.
func Since(f Feature) Version {
	if !f.known() {
		return Version{}
	}
	return features[f]
}
