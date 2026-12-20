package changes_test

import (
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/coretest"
)

func TestTheProposingToolNamesTheFieldsOfEachKindOfSetting(t *testing.T) {
	w := newWorld(t, "")
	for _, kind := range []string{changes.KindSetting, changes.KindClaudeSetting} {
		coretest.CheckContentFields(t, w.Harness, kind)
	}
}
