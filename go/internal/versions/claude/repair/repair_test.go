package repair

import (
	"testing"

	"nestbox/internal/versions/items"
)

const sum = "aa"

func TestNextStep(t *testing.T) {
	sound := Files{Version: "1.0.0", Exists: true, Regular: true, Executable: true, Recorded: sum}
	cases := []struct {
		name string
		f    func(*Files)
		want Step
	}{
		{"sound, not hashed", func(f *Files) {}, Fine},
		{"sound and hashed", func(f *Files) { f.Hashed, f.SHA = true, sum }, Fine},
		{"no recorded value: the file checks are all there is", func(f *Files) { f.Recorded = "" }, Fine},
		{"content matches, not executable", func(f *Files) { f.Executable, f.Hashed, f.SHA = false, true, sum }, Permissions},
		{"not executable, not hashed yet", func(f *Files) { f.Executable = false }, Hash},
		{"gone, link matches", func(f *Files) { f.Exists, f.LinkSHA = false, sum }, Link},
		{"damaged in place, link matches", func(f *Files) { f.Hashed, f.SHA, f.LinkSHA = true, "bb", sum }, Link},
		{"damaged, link differs", func(f *Files) { f.Hashed, f.SHA, f.LinkSHA = true, "bb", "cc" }, Download},
		{"gone, no link", func(f *Files) { f.Exists = false }, Download},
		{"gone, download failed", func(f *Files) { f.Exists, f.DownloadFailed = false, true }, Another},
		{"gone, nothing recorded to check a link", func(f *Files) { f.Exists, f.Recorded, f.LinkSHA = false, "", "x" }, Download},
	}
	for _, c := range cases {
		f := sound
		c.f(&f)
		if got := Next(f); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestPickAnother(t *testing.T) {
	cands := []Candidate{
		{Version: "3.0.0", State: items.InUse, RanHere: true, Sound: false},
		{Version: "2.9.0", State: items.Verified, RanHere: true, Sound: true},
		{Version: "3.1.0", State: items.Verified, RanHere: false, Sound: true},
		{Version: "3.2.0", State: "bad", RanHere: true, Sound: true},
		{Version: "3.3.0", State: items.Refused, RanHere: true, Sound: true},
		{Version: "2.8.0", State: items.Verified, RanHere: true, Sound: false},
	}
	if v, ok := Pick(cands, "3.0.0", false); !ok || v != "2.9.0" {
		t.Fatalf("auto: %q %v", v, ok)
	}
	if v, ok := Pick(cands, "3.0.0", true); !ok || v != "2.9.0" {
		t.Fatalf("off: %q %v", v, ok)
	}
	// With no version that ran here usable, auto mode takes a verified one
	// never run; off mode does not.
	cands[1].Sound = false
	if v, ok := Pick(cands, "3.0.0", false); !ok || v != "3.1.0" {
		t.Fatalf("auto: %q %v", v, ok)
	}
	if v, ok := Pick(cands, "3.0.0", true); ok {
		t.Fatalf("off mode took %q", v)
	}
	// The newest of several that ran here.
	cands = []Candidate{{Version: "2.9.0", State: items.Verified, RanHere: true, Sound: true},
		{Version: "2.10.0", State: "held", RanHere: true, Sound: true}}
	if v, _ := Pick(cands, "3.0.0", true); v != "2.10.0" {
		t.Fatalf("got %q", v)
	}
}

// A version below the lowest nestbox runs is never moved to, even when it is
// the only other sound one that ran here.
func TestPickNeverChoosesAVersionBelowTheMinimum(t *testing.T) {
	below := "2.1.300"
	cands := []Candidate{{Version: "3.0.0", State: items.InUse, RanHere: true},
		{Version: below, State: items.Verified, RanHere: true, Sound: true}}
	if v, ok := Pick(cands, "3.0.0", true); ok {
		t.Fatalf("off mode took %q", v)
	}
	if v, ok := Pick(cands, "3.0.0", false); ok {
		t.Fatalf("auto mode took %q", v)
	}
}
