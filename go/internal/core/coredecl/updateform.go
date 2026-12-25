package coredecl

import "nestbox/internal/api"

// UpdateForm is the documented form of nestbox update --json: the fields
// other programs may rely on. Each program's module writes its own part and
// may write more; tests of the modules compare the parts with this form.
type UpdateForm struct {
	Claude  ClaudeUpdateForm  `json:"claude" as:"claude_code" doc:"Claude Code"`
	Nestbox NestboxUpdateForm `json:"nestbox" doc:"nestbox itself"`
}

// UpdateChecks is what both parts say of the checks for a new version.
type UpdateChecks struct {
	Mode          string `json:"mode" doc:"auto or off"`
	LastCheckAt   string `json:"last_check_at" doc:"when it last checked for a new version; null before the first time" is:"time or empty"`
	LastOutcome   string `json:"last_outcome" doc:"what that check found, as a code; null before the first time" is:"text or null"`
	LastSuccessAt string `json:"last_success_at" doc:"when a check last succeeded; null before the first time" is:"time or empty"`
	CheckWarning  bool   `json:"check_warning" doc:"whether the checks have failed for long"`
}

// ClaudeUpdateForm is Claude Code's part.
type ClaudeUpdateForm struct {
	InUse   string `json:"in_use" as:"version" doc:"the version in use; null while there is none" is:"text or null"`
	Channel string `json:"channel" doc:"the release channel followed"`
	UpdateChecks
}

// NestboxUpdateForm is nestbox's own part.
type NestboxUpdateForm struct {
	Version string `json:"version" doc:"the version that runs"`
	api.SwitchForm
	UpdateChecks
}
