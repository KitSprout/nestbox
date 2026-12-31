package extform

import (
	"time"

	"nestbox/internal/api"
)

// The kinds of change of an installed extension that go through the user, with what
// their proposals hold. The module extensions carries them out.
const (
	KindSet    = "extension_set"
	KindRemove = "extension_remove"
	// OpSecrets gives a change that waits the secret settings typed at the terminal.
	// They are beside it, and nothing that is recorded or shown holds them.
	OpSecrets = "extension_secrets"
)

// SetContent is the content of a change of what was chosen for an extension.
type SetContent struct {
	Extension string `json:"extension" doc:"the extension" is:"its installed name"`
	Choices   Wanted `json:"choices" doc:"the choices that change, as nestbox extensions --json gives them"`
	// From is the revision of the row that the menu showed, Secrets the secret settings
	// that a value was typed for: it follows by OpSecrets.
	From    int64    `json:"from,omitempty" set:"command"`
	Secrets []string `json:"secrets,omitempty" set:"command"`
	// Unasked are the capabilities that a revert takes back to where nobody was asked
	// about them.
	Unasked []string `json:"unasked,omitempty" set:"nestbox"`
	// ServiceAlone changes the choice of the service and nothing beside it: an edited
	// manifest, which the command does not show, is not agreed to by it.
	ServiceAlone bool `json:"service_alone,omitempty" set:"command"`
}

// RemoveContent is the content of a change that takes an extension away.
type RemoveContent struct {
	Extension string `json:"extension" doc:"the extension; its data is kept" is:"its installed name"`
	From      int64  `json:"from,omitempty" set:"command"`
}

// SecretsArgs are the secret settings that a change of an extension waits for.
type SecretsArgs struct {
	ID     string            `json:"id" doc:"the change, while it waits for its yes"`
	Values map[string]string `json:"values" doc:"by the setting's key, the value typed; it is kept in a file that only the user reads, and in no record"`
}

// OpAfterSwitch answers what becomes of the extensions after a switch of versions.
const OpAfterSwitch = "extension_after_switch"

// AfterSwitch is what became of the extensions that rested after a switch that the user
// asked for, since the version switched to did not run them.
type AfterSwitch struct {
	// Switch is the id of that switch, "" for none since nestbox started; Over says that
	// each of them was gone through.
	Switch string    `json:"switch"`
	Over   bool      `json:"over"`
	Rows   []Brought `json:"rows"`
	// Changing are the extensions that a change prepares or switches now, a row's or not.
	Changing []string `json:"changing"`
}

// Brought is one of them.
type Brought struct {
	Name string `json:"name"`
	// Runs says that it was updated and runs again. Text says so, or why it rests and what
	// to do, as sentences.
	Runs bool   `json:"runs"`
	Text string `json:"text"`
}

const (
	KindAdd    = "extension_add"
	KindUpdate = "extension_update"
	// OpLook gives a command what its menu shows, and OpLookEnd says that the menu was
	// left without a change.
	OpLook    = "extension_look"
	OpLookEnd = "extension_look_end"
)

// AddContent is the content of a change that adds an extension.
type AddContent struct {
	Source  string `json:"source" doc:"what is added" is:"a folder's path, a repository's address, or a name of nestbox extensions available"`
	Name    string `json:"name,omitempty" doc:"the name its commands start with, instead of its own"`
	Choices Wanted `json:"choices,omitzero" doc:"what is chosen for it; what is left out takes its default"`
	// Look is what the menu was made from, Secrets the secret settings that a value was
	// typed for.
	Look    string   `json:"look,omitempty" set:"command"`
	Secrets []string `json:"secrets,omitempty" set:"command"`
}

// UpdateContent is the content of a change of an extension's version.
type UpdateContent struct {
	Extension string   `json:"extension" doc:"the extension" is:"its installed name"`
	Back      bool     `json:"back,omitempty" doc:"go back to the version before the last update, with its data as it was then" is:"true"`
	Choices   Wanted   `json:"choices,omitzero" doc:"what is chosen of what the version brings anew; what is left out takes its default"`
	Look      string   `json:"look,omitempty" set:"command"`
	Secrets   []string `json:"secrets,omitempty" set:"command"`
}

// LookArgs ask for what a menu shows: of an installed extension as it is, of what an
// update or a way back brings it, or of a source that is to be added.
type LookArgs struct {
	Extension string   `json:"extension,omitempty" doc:"the installed extension; left out for one that is to be added"`
	Update    bool     `json:"update,omitempty" doc:"fetch and check its latest version"`
	Back      bool     `json:"back,omitempty" doc:"check the version before its last update"`
	Source    api.Text `json:"source,omitempty" doc:"what is to be added, as it was typed"`
	Name      string   `json:"name,omitempty" doc:"the name it is to be added under, instead of its own"`
	Dir       api.Text `json:"dir,omitempty" doc:"the caller's working folder, where a relative path starts"`
	// Environ is the caller's environment, which git and a preparation run with. It is
	// kept in memory alone and never logged.
	Environ []api.Text `json:"environ,omitempty" doc:"the caller's environment, for git and for the extension's preparation"`
	Words   []string   `json:"words,omitempty" doc:"the words of nestbox's own that no extension may be named"`
}

// LookEndArgs name what was looked at.
type LookEndArgs struct {
	Look string `json:"look" doc:"what extension_look gave as look"`
}

// LookReply is what was found.
type LookReply struct {
	Look string `json:"look,omitempty" doc:"names what was fetched and checked, for the change that is made of it"`
	Name string `json:"name" doc:"the name it has, or is to have"`
	// Row and Manifest are of the installed extension, Problem and Fix why it cannot be
	// used; Rests says that nothing of it may be run.
	Row          Row      `json:"row" doc:"what is kept of the installed extension"`
	Manifest     string   `json:"manifest,omitempty" doc:"its manifest, as its files have it"`
	Agreed       string   `json:"agreed,omitempty" doc:"its manifest, as it was last taken up"`
	Secrets      []string `json:"secrets,omitempty" doc:"its secret settings that have a value"`
	Problem      string   `json:"problem,omitempty" doc:"why it cannot be used"`
	Fix          string   `json:"fix,omitempty" doc:"what to do about that"`
	Rests        bool     `json:"rests,omitempty" doc:"nothing of it may be run"`
	ReportReason string   `json:"report_reason,omitempty" doc:"why its last report was not taken"`
	Data         string   `json:"data,omitempty" doc:"where its data is kept, or was kept from before"`
	// New is the manifest of the version that was fetched or looked at, and Version its
	// number; Nothing says instead that there is nothing to change.
	New         string   `json:"new,omitempty" doc:"the manifest of the version that is to run"`
	Version     string   `json:"version,omitempty" doc:"that version"`
	Source      Source   `json:"source" doc:"where it comes from"`
	Environment string   `json:"environment,omitempty" doc:"the entry of its environment that is tried first"`
	Nothing     string   `json:"nothing,omitempty" doc:"why there is nothing to change"`
	Title       string   `json:"title,omitempty" doc:"what cannot be added, with problems"`
	Problems    []string `json:"problems,omitempty" doc:"why it cannot be added"`
}

// FetchLimit is how long a fetch waits for git.
const FetchLimit = 10 * time.Minute
