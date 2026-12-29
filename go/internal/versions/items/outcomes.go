package items

import "slices"

// The outcomes of a check, one set of words for every kind.
const (
	UpToDate    = "up_to_date"   // the newest version is in use
	NewVersion  = "new_version"  // one was found
	Waits       = "waiting"      // one was found that an update by itself does not take
	CheckFailed = "check_failed" // the source was not reached or not read
	NotChecked  = "not_checked"
)

// The codes that go with an outcome.
const (
	ReasonConversion   = "conversion"    // it stops every service
	ReasonExtension    = "extension"     // an installed extension stands against it
	ReasonBelowMinimum = "below_minimum" // it is below the lowest version allowed
	ReasonFetch        = "fetch_failed"  // it was found, and could not be fetched
)

// An outcome as it is stored, and the word that its kind's part has for it, which
// is the one that was stored before.
type outcome struct{ kind, former, word, reason string }

var outcomes = []outcome{
	{Claude, "up_to_date", UpToDate, ""},
	{Claude, "new_version", NewVersion, ""},
	{Claude, "new_version_waits", NewVersion, ""},
	{Claude, "below_minimum", Refused, ReasonBelowMinimum},
	{Claude, "failed", CheckFailed, ""},
	{Nestbox, "current", UpToDate, ""},
	{Nestbox, "new", NewVersion, ""},
	{Nestbox, "failed", CheckFailed, ""},
	{Nestbox, "clash", Waits, ReasonExtension},
	{Nestbox, "waiting", Waits, ReasonConversion},
	{Nestbox, "no_key", NotChecked, ""},
}

// Outcome is a part's word for an outcome as it is stored: the word of every
// kind, and the code that goes with it. A word without another one is stored as
// it is.
func Outcome(kind, former string) (word, reason string) {
	i := slices.IndexFunc(outcomes, func(o outcome) bool { return o.kind == kind && o.former == former })
	if i < 0 {
		return former, ""
	}
	return outcomes[i].word, outcomes[i].reason
}

// Former is the part's word for a stored outcome.
func Former(kind, word, reason string) string {
	for _, o := range outcomes {
		if o.kind == kind && o.word == word && (o.reason == "" || o.reason == reason) {
			return o.former
		}
	}
	return word
}
