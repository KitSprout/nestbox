package folders

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

// The entry's text of this version is the last one known, and those that
// releases have written are known for good: with a new text the former one stays
// in the list, and the first release that has the new one is added below.
func TestTheEntrysTextsOfAllReleasesAreKnown(t *testing.T) {
	t.Parallel()
	if last, now := entryTexts[len(entryTexts)-1], fmt.Sprintf("%x", sha256.Sum256(EntryText())); last != now || !IsEntryText(EntryText()) {
		t.Errorf("the entry's text has changed: add %q after the last one in entryTexts and keep the others", now)
	}
	for since, sum := range map[string]string{
		"0.2.0": "a5ca4ec09793eb1c44b09c3ddee11ab180c1be569930565064d3859c0443bb55",
		"0.5.0": "21751479a95f2fbafe3a963679c8f0e7def4647928bab3845309b4e947bd9315",
	} {
		known := false
		for _, s := range entryTexts {
			known = known || s == sum
		}
		if !known {
			t.Errorf("the text that releases since %s have written is no longer known: put %s back into entryTexts", since, sum)
		}
	}
	if IsEntryText(nil) || IsEntryText(append(EntryText(), "mine"...)) {
		t.Error("a text of the user's counts as nestbox's")
	}
}
