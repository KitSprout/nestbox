package parties

import (
	"fmt"

	"nestbox/internal/decl"
	"nestbox/internal/inbox/rules"
	"nestbox/internal/settings"
)

// Scopes of sending.
const (
	scopeHost   = "host"
	scopeFolder = "folder"
)

// Settings keys of the sending scope and of the rules.
var (
	keyDefaultScope = settings.String("defaults.messaging.scope", scopeHost, decl.Host,
		settings.Confirm(decl.Confirmed), settings.OneOf(scopeHost, scopeFolder),
		settings.Doc("The host default of folder.messaging.scope and entry.messaging.scope."),
		settings.Details("It counts for every folder, and for the entry, without a value of its own. `folder.messaging.scope` "+
			"says what each value allows."),
		settings.Example("folder", "Let sessions write only to their own folder and the entry."))
	keyDefaultPairs = settings.Items("defaults.messaging.scope_pairs", []any{}, decl.Host,
		settings.Confirm(decl.Confirmed), settings.Valid(checkPairs), settings.DefaultText("[]"),
		settings.Doc("The host default of folder.messaging.scope_pairs and entry.messaging.scope_pairs."),
		settings.Details("Each item is a table with `to`, the folder that may be written to, and `from`, the folder that may "+
			"write. Without `from` it holds for every folder. The pairs count only where the scope is `folder`."),
		settings.Example(`'[{from = "web", to = "docs"}]'`, "Let web's sessions also write to docs."))
	keyFolderScope = settings.Inherit("folder.messaging.scope", decl.Folder, keyDefaultScope,
		settings.Doc("Where the folder's sessions may send: host, anywhere on this host; folder, only to "+
			"their own folder, the entry and the scope pairs."),
		settings.Details("A message outside the scope is refused and kept, so that you can read it with `nestbox blocked`."),
		settings.Example("folder", "Let a folder's sessions write only to their own folder and the entry."))
	keyFolderPairs = settings.Inherit("folder.messaging.scope_pairs", decl.Folder, keyDefaultPairs,
		settings.Doc("Extra {from, to} pairs of folders a folder restricted to itself may send between."),
		settings.Details("Each item is a table with `to`, the folder that may also be written to. The pairs count only where "+
			"`folder.messaging.scope` is `folder`."),
		settings.Example(`'[{to = "docs"}]'`, "Let a restricted folder also write to docs."))
	keyEntryScope = settings.Inherit("entry.messaging.scope", decl.Entry, keyDefaultScope,
		settings.Doc("Where the entry's sessions may send: host, anywhere on this host; folder, only to "+
			"the entry itself and its scope pairs."),
		settings.Details("What folders may send to the entry does not depend on it."),
		settings.Example("folder", "Let the entry's sessions write only to the folders you name in the pairs."))
	keyEntryPairs = settings.Inherit("entry.messaging.scope_pairs", decl.Entry, keyDefaultPairs,
		settings.Doc("The folders that an entry restricted to itself may also send to, as {from, to} pairs."),
		settings.Details("Each item is a table with `to`, the folder that the entry may also write to. The pairs count only where "+
			"`entry.messaging.scope` is `folder`."),
		settings.Example(`'[{to = "docs"}]'`, "Let a restricted entry also write to docs."))
	keyUntargeted = settings.String("rules.default_handler.untargeted", "", decl.Rules,
		settings.Confirm(decl.Confirmed),
		settings.Doc("The folder that handles messages sent with no target; empty: the entry."),
		settings.Takes("a folder's short name"),
		settings.Details("A message without a target goes to the first rule of `rules.dispatch` that matches, then to this "+
			"folder, then to the entry."),
		settings.Example("notes", "Give such messages to notes."))
	keyDispatch = settings.Items("rules.dispatch", []any{}, decl.Rules, settings.Confirm(decl.Confirmed),
		settings.Valid(checkDispatch), settings.DefaultText("unset"),
		settings.Doc("The [[dispatch]] rules: from, label and to; the first that matches an untargeted message names its folder."),
		settings.Takes("a list of tables"),
		settings.Details("Each rule is a table. `to` is the folder that gets the message. `from` (a folder, a session's "+
			"address or `nestbox`) and `label` narrow it, each one text or a list; what is left out matches "+
			"everything. A rule whose folder is not listed is skipped, and the event `rules_disabled` names it."),
		settings.Example(`'[{label = "docs", to = "docs"}]'`, "Send messages labelled docs to the folder docs."))
)

// Keys are the keys of the sending scope and of the rules for a message without a target.
func Keys() []decl.Key {
	return []decl.Key{keyDefaultScope, keyDefaultPairs, keyFolderScope, keyFolderPairs, keyEntryScope, keyEntryPairs, keyUntargeted, keyDispatch}
}

// checkPairs checks a list of scope pairs: tables with a folder in to and
// optionally one in from.
func checkPairs(items []any) error {
	for i, it := range items {
		t, ok := it.(map[string]any)
		if !ok {
			return fmt.Errorf("item %d must be a table {from, to}", i+1)
		}
		if s, ok := t["to"].(string); !ok || s == "" {
			return fmt.Errorf("item %d needs to, a folder's short name", i+1)
		}
		if v, ok := t["from"]; ok {
			if _, ok := v.(string); !ok {
				return fmt.Errorf("item %d: from must be a folder's short name", i+1)
			}
		}
	}
	return nil
}

// checkDispatch checks the dispatch rules.
func checkDispatch(items []any) error {
	_, err := rules.Parse(items)
	return err
}
