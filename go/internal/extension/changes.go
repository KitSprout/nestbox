package extension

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
