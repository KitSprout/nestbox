package claudecli

import "testing"

func TestFeaturesByVersion(t *testing.T) {
	cases := []struct {
		f     Feature
		since string
	}{
		{ServiceSettingsFile, "2.1.321"},
		{SameComputer, "2.1.323"},
		{ExitCodes, "2.1.325"},
		{ChildLogs, "2.1.332"},
		{InterruptHook, "2.1.335"},
		{SessionTitle, "2.1.336"},
		{StopsOnAccountChange, "2.1.340"},
	}
	if len(cases) != len(features) {
		t.Fatalf("the table has %d features, the test %d", len(features), len(cases))
	}
	for _, c := range cases {
		if got, want := Since(c.f), mustVersion(t, c.since); got != want {
			t.Errorf("feature %d since %s, want %s", c.f, got, want)
		}
	}
}

func TestMinimumIsTheServiceSettingsFile(t *testing.T) {
	if MinVersion != Since(ServiceSettingsFile) {
		t.Fatalf("minimum %s, service settings file from %s", MinVersion, Since(ServiceSettingsFile))
	}
	if Since(Feature(-1)) != (Version{}) || Since(Feature(len(features)+5)) != (Version{}) {
		t.Fatal("an unknown feature has a version")
	}
}
