package coredecl

import (
	"encoding/json"

	"nestbox/internal/api"
)

// UpdateForm is the documented form of nestbox update --json: the fields
// other programs may rely on. Each program's module writes its own part; a
// test of each compares the part with this form, so that none is given and
// left out of the answer.
type UpdateForm struct {
	Claude  ClaudeUpdateForm  `json:"claude" as:"claude_code" doc:"Claude Code"`
	Nestbox NestboxUpdateForm `json:"nestbox" doc:"nestbox itself"`
}

// UpdateChecks is what both parts say of the checks for a new version.
type UpdateChecks struct {
	Mode          string `json:"mode" doc:"auto or off"`
	LastCheckAt   string `json:"last_check_at" doc:"when it last checked for a new version; null before the first time" is:"time or empty"`
	LastOutcome   string `json:"last_outcome" doc:"how its updates stand: up_to_date, new_version, switching (a switch is under way), waiting (an update by itself does not take the version), refused (its content is wrong, or it is below the lowest version allowed), bad (it did not run here), held (something stands against its use), check_failed, or not_checked"`
	LastReason    string `json:"last_reason" doc:"why, as a code, such as conversion, bad_signature or no_hook_signal; null when there is none" is:"text or null"`
	LastFound     string `json:"last_found" doc:"the version that is about, one not yet in use; null when there is none" is:"text or null"`
	LastText      string `json:"last_text" doc:"the same in words, as nestbox update and nestbox status show it"`
	LastSuccessAt string `json:"last_success_at" doc:"when a check last succeeded; null before the first time" is:"time or empty"`
	CheckWarning  bool   `json:"check_warning" doc:"whether the checks have failed for long"`
}

// ClaudeUpdateForm is Claude Code's part.
type ClaudeUpdateForm struct {
	InUse   string `json:"in_use" as:"version" doc:"the version in use; null while there is none" is:"text or null"`
	Channel string `json:"channel" doc:"the release channel followed; null before the first check" is:"text or null"`
	Waiting string `json:"waiting" as:"pending_version" doc:"the version being brought in; null when there is none" is:"text or null"`
	Rollout string `json:"rollout" doc:"how far that is: canary (one folder first), rollout (every folder) or rollback; null when there is none" is:"text or null"`
	UpdateChecks
}

// NestboxUpdateForm is nestbox's own part.
type NestboxUpdateForm struct {
	Version string `json:"version" doc:"the version that runs"`
	Checks  string `json:"checks" as:"no_checks" doc:"why it checks for no new version: platform_updates (the platform updates it) or no_release_key; null when it does check" is:"text or null"`
	api.SwitchForm
	UpdateChecks
}

// answerUpdate makes of the modules' parts what the form describes.
func answerUpdate(reply json.RawMessage, _ bool) (any, error) { return api.UpdateFields(reply), nil }
