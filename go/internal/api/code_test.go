package api

import "testing"

func TestOnlyYOrYesInAnyWidthOrCaseIsYes(t *testing.T) {
	fullWidthYes := string([]rune{0xFF59, 0xFF45, 0xFF53}) // y e s in full-width letters
	zeroWidthSpace := string(rune(0x200B))
	ideographicSpace := string(rune(0x3000))
	for in, want := range map[string]bool{
		"y": true, "Y": true, "yes": true, " YES \t": true, fullWidthYes: true,
		"y" + zeroWidthSpace + "es": true, ideographicSpace + "y" + ideographicSpace: true,
		"": false, "n": false, "no": false, "yeah": false, "ye s": false, "AC3D": false, "y y": false,
	} {
		if got := IsYes(in); got != want {
			t.Errorf("IsYes(%q) = %v, want %v", in, got, want)
		}
	}
}
