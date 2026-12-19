package coredecl

// UpdateForm is the documented form of nestbox update --json: the fields
// other programs may rely on. Each program's module writes its own part and
// may write more; tests of the modules compare the parts with this form.
type UpdateForm struct {
	Claude  ClaudeUpdateForm  `json:"claude" doc:"Claude Code"`
	Nestbox NestboxUpdateForm `json:"nestbox" doc:"nestbox itself"`
}

// UpdateChecks is what both parts say of the checks for a new version.
type UpdateChecks struct {
	Mode          string `json:"mode" doc:"auto or off"`
	LastCheckAt   string `json:"last_check_at" doc:"when it last looked for a new version; empty before the first time" is:"time or empty"`
	LastOutcome   string `json:"last_outcome" doc:"what that look found, as a code"`
	LastSuccessAt string `json:"last_success_at" doc:"when a look last succeeded; empty before the first time" is:"time or empty"`
	CheckWarning  bool   `json:"check_warning" doc:"whether the looks have failed for long"`
}

// ClaudeUpdateForm is Claude Code's part.
type ClaudeUpdateForm struct {
	InUse   string `json:"in_use" doc:"the version in use"`
	Channel string `json:"channel" doc:"the release channel followed"`
	UpdateChecks
}

// NestboxUpdateForm is nestbox's own part.
type NestboxUpdateForm struct {
	Version         string `json:"version" doc:"the version that runs"`
	SwitchingTo     string `json:"switching_to" doc:"the version a switch under way goes to; empty when there is none"`
	SwitchingDoneAt string `json:"switching_done_at" doc:"when that switch should end; empty while it waits for idle folders" is:"time or empty"`
	UpdateChecks
}
