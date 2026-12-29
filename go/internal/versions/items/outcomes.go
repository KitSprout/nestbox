package items

import "nestbox/internal/core/coredecl"

// words are the outcomes that a check can come to.
var words = map[string]bool{coredecl.OutcomeUpToDate: true, coredecl.OutcomeNewVersion: true, coredecl.OutcomeWaiting: true,
	coredecl.OutcomeRefused: true, coredecl.OutcomeBad: true, coredecl.OutcomeHeld: true, coredecl.OutcomeCheckFailed: true,
	coredecl.OutcomeNotChecked: true}

// outcomeRead is a stored outcome as this version has it. An earlier warden kept a
// version that could not be fetched as one found, with that as the reason; a word that
// is none of ours, as of a later version, is no outcome.
func outcomeRead(word, reason string) (string, string) {
	switch {
	case word == coredecl.OutcomeNewVersion && reason == coredecl.ReasonFetchFailed:
		return coredecl.OutcomeCheckFailed, reason
	case !words[word]:
		return "", ""
	}
	return word, reason
}
