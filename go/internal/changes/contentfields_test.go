package changes_test

import (
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/changes/view"
	"nestbox/internal/coretest"
)

func TestTheProposingToolNamesTheFieldsOfEachKindOfSetting(t *testing.T) {
	w := newWorld(t, "")
	for _, kind := range []string{changes.KindSetting, changes.KindClaudeSetting} {
		coretest.CheckContentFields(t, w.Harness, kind)
	}
}

// A value a file sets is told as set, the default's own value too; one that
// only takes the default is not.
func TestSettingsSayWhetherAFileSetsTheValueNotWhetherItDiffersFromTheDefault(t *testing.T) {
	interval := func(w *world) (value string, set bool) {
		for _, v := range w.show(coretest.Other(), view.ShowArgs{}).Nestbox {
			if v.Key == "usage.interval" {
				return v.Value, v.Set
			}
		}
		t.Fatal("no usage.interval")
		return
	}
	value, set := interval(newWorld(t, ""))
	if set {
		t.Errorf("the default %s is told as set", value)
	}
	if got, set := interval(newWorld(t, "[usage]\ninterval = "+value+"\n")); got != value || !set {
		t.Errorf("written as its default: %s, set %v", got, set)
	}
}
