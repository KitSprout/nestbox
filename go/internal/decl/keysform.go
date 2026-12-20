package decl

// KeysForm is the answer of nestbox settings keys.
type KeysForm struct {
	Keys []KeyRow `json:"keys" doc:"every settings key"`
}

// KeyRow is one settings key in that answer.
type KeyRow struct {
	Name         string `json:"name" doc:"the key, as nestbox settings set takes it"`
	Default      string `json:"default" doc:"its default as a settings file writes it, or in words: unset, required, the hostname, or [defaults] for the value of the key under defaults"`
	Scope        string `json:"scope" doc:"whose setting it is: host, folder, entry or rules"`
	Confirmation string `json:"confirmation" doc:"C when a change asks for confirmation, A when it is applied at once"`
	Effect       string `json:"effect" doc:"when a change takes effect: now, r (the service's next restart), s (each service's next start) or i (when the folder is idle)"`
	Description  string `json:"description" doc:"what it is for"`
	Reserved     string `json:"reserved,omitempty" doc:"why it has no effect in this version"`
}
