package api

// VersionForm is the answer of nestbox version --json. Every version of nestbox reads
// version and words, by their names, of one that it would switch to.
type VersionForm struct {
	Version string `json:"version" doc:"the version of the nestbox command"`
	Test    bool   `json:"test" doc:"whether it is a build for tests"`
	// Words let a nestbox that would switch to this one check them against
	// the installed extensions' names first.
	Words      []string         `json:"words" doc:"the first words of its own commands, the earlier ones included"`
	Nestbox    *NestboxVersions `json:"nestbox" doc:"the nestbox that runs on this host; without its answer only the switches, from their record"`
	ClaudeCode *ClaudeVersions  `json:"claude_code" doc:"the Claude Code that the services use"`
}

// NestboxVersions says how the versions of nestbox stand.
type NestboxVersions struct {
	Version string `json:"version" doc:"the version that runs" is:"text or null"`
	KindVersions
	UpdatedBy             string         `json:"updated_by" doc:"who installs its updates: nestbox or platform" is:"text or null"`
	LastTry               string         `json:"last_try" doc:"how an update that was asked for ended before its switch began; null when none did since the last switch" is:"text or null"`
	FoldersOnOtherVersion []OtherVersion `json:"folders_on_other_version" doc:"the folders whose service still runs another nestbox version" is:"list or null"`
}

// ClaudeVersions says how those of Claude Code stand.
type ClaudeVersions struct {
	Version string `json:"version" doc:"the version in use; null while there is none" is:"text or null"`
	State   string `json:"state" doc:"ok, repairing, or unavailable when no usable version is there"`
	KindVersions
	Channel string    `json:"channel" doc:"the release channel followed" is:"text or null"`
	Missing []Missing `json:"missing" doc:"what the version in use lacks of what nestbox uses"`
}

// KindVersions is what is said of the versions of either.
type KindVersions struct {
	Switch           *SwitchUnderWay `json:"switch" doc:"the switch under way; null when there is none"`
	Outcome          string          `json:"outcome" doc:"how its updates stand: up_to_date, new_version, switching (a switch is under way), waiting (an update by itself does not take the version), refused (its content is wrong, or it is below the lowest version allowed), bad (it did not run here), held (something stands against its use), check_failed, or not_checked" is:"text or null"`
	Reason           string          `json:"reason" doc:"why, as a code, such as conversion, bad_signature or no_hook_signal; null when there is none" is:"text or null"`
	Detail           string          `json:"detail" doc:"what that code does not say, in words; null when it says all" is:"text or null"`
	Available        string          `json:"available" doc:"a newer version found and not yet in use; null when there is none" is:"text or null"`
	Mode             string          `json:"mode" doc:"the update mode in effect, auto or off" is:"text or null"`
	LastCheckAt      string          `json:"last_check_at" doc:"when it last checked for a new version; null before the first time" is:"time or empty"`
	CheckFailedSince string          `json:"check_failed_since" doc:"since when every check has failed; null when the last one succeeded" is:"time or empty"`
	LastSwitch       *LastSwitch     `json:"last_switch" doc:"the last switch to another version, once it had ended; null when none is known"`
	NotRead          []string        `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

// SwitchUnderWay is a switch to another version.
type SwitchUnderWay struct {
	To         string `json:"to" doc:"the version it goes to"`
	Stage      string `json:"stage" doc:"how far it is: of nestbox fetch, check, warden, services, backup, convert, keeper or start; of Claude Code canary (one folder first), rollout (every folder) or rollback"`
	Since      string `json:"since" doc:"when that stage began; null when that is not known" is:"time or empty"`
	EndsAt     string `json:"ends_at" doc:"when a trial that is under way ends; null when none is" is:"time or empty"`
	WaitingFor string `json:"waiting_for" doc:"what it waits for: idle (the folders below), or the job that must end first, such as login_renewal or backup; null when it waits for nothing" is:"text or null"`
	// Folders are those that must be idle first.
	Folders []string `json:"folders" doc:"the folders that must be idle first; empty when it does not wait for that"`
	// Unsettled is the way out where nothing drives it.
	Unsettled string `json:"unsettled" doc:"what to do where nothing brings it to its end; null while something does" is:"text or null"`
}

// LastSwitch is how the last switch to another version ended.
type LastSwitch struct {
	From    string      `json:"from" doc:"the version before" is:"text or null"`
	To      string      `json:"to" doc:"the version it went to"`
	At      string      `json:"at" doc:"when it ended" is:"time or empty"`
	Outcome string      `json:"outcome" doc:"done, returned (the version before runs again) or failed"`
	AskedBy *SwitchedBy `json:"asked_by" doc:"who asked for it; null when it came by itself"`
	Stage   string      `json:"stage" doc:"the stage in which it failed; null when it did not" is:"text or null"`
	Code    string      `json:"code" doc:"why it failed, as a code; null when it did not" is:"text or null"`
	Detail  string      `json:"detail" doc:"why, in words; null when nothing more is known" is:"text or null"`
	Notes   []string    `json:"notes" doc:"what a conversion of the stored data could not keep as it was"`
}

// SwitchedBy is who asked for a switch.
type SwitchedBy struct {
	Type    string `json:"type" doc:"terminal, session or program"`
	Session string `json:"session" doc:"the address of that session; null when it was none, or is not known" is:"text or null"`
}

// OtherVersion is a folder whose service runs another version than the one in use.
type OtherVersion struct {
	Folder  string `json:"folder" doc:"the folder's short name"`
	Version string `json:"version" doc:"the version its service runs"`
	Hold    string `json:"hold" doc:"why its service is not restarted, as a code; null when nothing holds it" is:"text or null"`
}

// Missing is something that a version of Claude Code lacks.
type Missing struct {
	Capability string `json:"capability" doc:"its name"`
	What       string `json:"what" doc:"what it is"`
	Instead    string `json:"instead" doc:"what holds without it"`
}

// StandingOf is how the versions stand, for their text. inUse is the version in use, which what
// stands against a version is about where none is available.
func (k *KindVersions) StandingOf(inUse string) Standing {
	s := Standing{Outcome: k.Outcome, Reason: k.Reason, Detail: k.Detail, Version: k.Available}
	if u := k.Switch; u != nil {
		s.Version, s.Stage = u.To, u.Stage
	}
	if s.Version == "" {
		s.Version = inUse
	}
	return s
}

// UpdateResult is the answer of nestbox update --json: how the update it asked for
// ended.
type UpdateResult struct {
	Message    string            `json:"message" doc:"the result as a person reads it"`
	Outcome    string            `json:"outcome" doc:"done (the new version runs), up_to_date, returned (the version before runs again), failed (nothing was changed), started (the command ended before the update, which goes on), unknown (the command could not follow it to its end), or not_checked"`
	From       string            `json:"from" doc:"the nestbox that ran before" is:"text or null"`
	To         string            `json:"to" doc:"the nestbox it was updated to, or was to be; null when there was none" is:"text or null"`
	Stage      string            `json:"stage" doc:"the stage in which it failed or was seen last, as nestbox version names it; null when it did not fail, or before the first one" is:"text or null"`
	Code       string            `json:"code" doc:"why it failed, as one word, such as no_space, running, check_failed, bad_signature, start_failed, unknown_run or cancelled; null when it did not" is:"text or null"`
	Detail     string            `json:"detail" doc:"why it failed, in words" is:"text or null"`
	ClaudeCode ClaudeResult      `json:"claude_code" doc:"how Claude Code stands by then, which is updated beside it and can go on after the command"`
	Extensions []ResultExtension `json:"extensions" doc:"the installed extensions that do not run on the new nestbox"`
	Notes      []string          `json:"notes" doc:"what a conversion of the stored data could not keep as it was"`
}

// ClaudeResult is Claude Code's part of an update asked for.
type ClaudeResult struct {
	From    string `json:"from" doc:"the version in use when the command began" is:"text or null"`
	To      string `json:"to" doc:"the version now in use, or the one a switch under way goes to; null when it is the same one" is:"text or null"`
	Outcome string `json:"outcome" doc:"done, or the outcome that nestbox version gives; null when it is not known" is:"text or null"`
}

// ResultExtension is an extension that does not run on a version of nestbox.
type ResultExtension struct {
	Name    string `json:"name" doc:"its name"`
	Version string `json:"version" doc:"its version"`
	Reason  string `json:"reason" doc:"why it does not run"`
}
