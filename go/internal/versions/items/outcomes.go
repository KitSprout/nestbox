package items

import "nestbox/internal/api"

// words are the outcomes that a check can come to.
var words = map[string]bool{api.OutcomeUpToDate: true, api.OutcomeNewVersion: true, api.OutcomeWaiting: true,
	api.OutcomeRefused: true, api.OutcomeBad: true, api.OutcomeHeld: true, api.OutcomeCheckFailed: true,
	api.OutcomeNotChecked: true}

// outcomeRead is a stored outcome as this version has it. An earlier warden kept a
// version that could not be fetched as one found, with that as the reason; a word that
// is none of ours, as of a later version, is no outcome.
func outcomeRead(word, reason string) (string, string) {
	switch {
	case word == api.OutcomeNewVersion && reason == api.ReasonFetchFailed:
		return api.OutcomeCheckFailed, reason
	case !words[word]:
		return "", ""
	}
	return word, reason
}
