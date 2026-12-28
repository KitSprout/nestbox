package envelope

// Report is the report of the computer. A null in it is a value that is not
// known, or that there is none of.
type Report struct {
	Since    Time       `json:"since" doc:"the beginning of the period" need:"yes"`
	Until    Time       `json:"until" doc:"its end" need:"yes"`
	Every    *string    `json:"every" doc:"live, or the interval in force as 1h" need:"yes"`
	TimeZone string     `json:"time_zone" doc:"the computer's time zone, which a day is in" need:"yes"`
	Host     ReportHost `json:"host" doc:"the computer" need:"yes"`
	Accounts Accounts   `json:"accounts" doc:"whose each account is" need:"yes"`
	Usage    Usage      `json:"usage" doc:"readings of the accounts' limits: the newest one at or before since, each that differs from the one before it, and the newest there is" need:"yes"`
	Tokens   Tokens     `json:"tokens" doc:"the calls and tokens by hour, account and model; rows can be older than since, when they could not be read before" need:"yes"`
	Days     FolderDays `json:"folder_days" doc:"each folder's restarts, time offline and time unobserved, by day" need:"yes"`
}

// ReportHost is the computer and what runs there.
type ReportHost struct {
	ID         string  `json:"id" doc:"a random id of this installation, which stays when the computer is renamed" need:"yes"`
	Name       string  `json:"name" doc:"its name" need:"yes"`
	System     string  `json:"system" doc:"macos, linux, ha-addon or unraid" need:"yes"`
	User       string  `json:"user" doc:"the system user's name" need:"yes"`
	Nestbox    string  `json:"nestbox" doc:"the version of Nestbox in use" need:"yes"`
	ClaudeCode *string `json:"claude_code" doc:"the version of Claude Code in use" need:"yes"`
	Login      *Login  `json:"login" doc:"the login that the services use; null while none was read" need:"yes"`
}

// Login is a login of Claude Code.
type Login struct {
	Login   string  `json:"login" doc:"its name: default for the one that all services share" need:"yes"`
	Account *string `json:"account" doc:"the id of its account, the one last read also while logged out" need:"yes"`
	State   string  `json:"state" doc:"whether it is valid" need:"yes" one:"valid invalid unknown"`
	Expires Expires `json:"expires" doc:"when it ends" need:"yes"`
}

// Expires is the span in which a login ends.
type Expires struct {
	Earlier *Time `json:"earlier" doc:"at the earliest; null where that is not known" need:"yes"`
	Later   *Time `json:"later" doc:"at the latest; null where that is not known" need:"yes"`
}

// Part is what every part of the report has beside its rows.
type Part struct {
	State  string  `json:"state" doc:"ok, off (the user turned the record off) or unknown (it could not be read); in the last two rows is empty, which does not mean that nothing was used" need:"yes" one:"ok off unknown"`
	Reason *string `json:"reason" doc:"with unknown, why, as a code" need:"yes"`
}

// Accounts are the accounts that the other parts name.
type Accounts struct {
	Part
	Rows List[Account] `json:"rows" doc:"a row for each account; its key is account" need:"yes"`
}

// Account is whose an account is.
type Account struct {
	Account      string  `json:"account" doc:"its id" need:"yes"`
	Email        *string `json:"email" doc:"the e-mail address, as last read" need:"yes"`
	Organization *string `json:"organization" doc:"the organisation, as last read" need:"yes"`
	Plan         *string `json:"plan" doc:"the plan that its newest reading says" need:"yes"`
}

// Usage are the readings of the limits.
type Usage struct {
	Part
	Rows List[Reading] `json:"rows" doc:"a row for each reading; its key is account and read_at together" need:"yes"`
}

// Reading is one reading of an account's limits.
type Reading struct {
	Account string      `json:"account" doc:"whose reading it is" need:"yes"`
	ReadAt  Time        `json:"read_at" doc:"when it was read" need:"yes"`
	Login   string      `json:"login" doc:"the login it was read by" need:"yes"`
	Plan    *string     `json:"plan" doc:"the plan then" need:"yes"`
	State   string      `json:"state" doc:"whether it could be read" need:"yes" one:"ok unknown"`
	Reason  *string     `json:"reason" doc:"with unknown, why" need:"yes"`
	Quotas  List[Quota] `json:"quotas" doc:"the limits" need:"yes"`
}

// Quota is one limit.
type Quota struct {
	Kind     string   `json:"kind" doc:"Claude Code's name of the limit" need:"yes"`
	Scope    *string  `json:"scope" doc:"what it is limited to, such as a model" need:"yes"`
	Percent  *float64 `json:"percent" doc:"how much of it is used, 0 to 100" need:"yes"`
	ResetsAt *Time    `json:"resets_at" doc:"when it starts again" need:"yes"`
	Severity *string  `json:"severity" doc:"Claude Code's word for how near it is" need:"yes"`
}

// Tokens are the tokens by hour.
type Tokens struct {
	Part
	Rows List[Hour] `json:"rows" doc:"a row for each hour, account and model; all rows of an hour together are one key" need:"yes"`
}

// Hour are the calls of one hour under one account to one model.
type Hour struct {
	Hour         Time     `json:"hour" doc:"the start of the hour" need:"yes"`
	Account      *string  `json:"account" doc:"the account under which the session was begun; null when nothing says so" need:"yes"`
	Model        string   `json:"model" doc:"the model" need:"yes"`
	Calls        int64    `json:"calls" doc:"how many calls" need:"yes" min:"0"`
	Input        int64    `json:"input" doc:"the tokens sent, those of the cache left out" need:"yes" min:"0"`
	Output       int64    `json:"output" doc:"the tokens written" need:"yes" min:"0"`
	CacheWrite5m int64    `json:"cache_write_5m" doc:"the tokens written to the cache for five minutes" need:"yes" min:"0"`
	CacheWrite1h int64    `json:"cache_write_1h" doc:"the tokens written to the cache for an hour" need:"yes" min:"0"`
	CacheRead    int64    `json:"cache_read" doc:"the tokens read from the cache" need:"yes" min:"0"`
	CostUSD      *float64 `json:"cost_usd" doc:"an estimate of what the calls would cost at the API's present prices, in US dollars; it is no bill, and null when a price is not known" need:"yes"`
}

// FolderDays are the folders' days.
type FolderDays struct {
	Part
	Rows List[FolderDay] `json:"rows" doc:"a row for each folder and day; its key is folder and day together" need:"yes"`
}

// FolderDay is one day of one folder.
type FolderDay struct {
	Folder            string       `json:"folder" doc:"the folder's short name" need:"yes"`
	Day               string       `json:"day" doc:"the day in the computer's time zone, as 2026-12-31" need:"yes"`
	Restarts          int64        `json:"restarts" doc:"the restarts of its service" need:"yes" min:"0"`
	UnplannedRestarts int64        `json:"unplanned_restarts" doc:"those after it ended by itself or could not be reached" need:"yes" min:"0"`
	OfflineSeconds    int64        `json:"offline_seconds" doc:"the time not online" need:"yes" min:"0"`
	UnobservedSeconds int64        `json:"unobserved_seconds" doc:"the time that the computer or Nestbox was not running, which is not in offline_seconds" need:"yes" min:"0"`
	Versions          List[string] `json:"versions" doc:"the versions of Claude Code that ran" need:"yes"`
}
