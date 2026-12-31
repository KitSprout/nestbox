package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/releases"
)

// A release is refused where the data of an earlier one from 0.4.1 on cannot come to it by
// updates alone, by the rule that an installed nestbox goes by.
func TestAReleaseToWhichAnEarlierOneHasNoWayIsRefused(t *testing.T) {
	const none = "the data of "
	for name, c := range map[string]struct {
		from    string            // what the new release converts from
		earlier map[string]string // the earlier releases, with what each converts from
		want    string            // in the refusal; "" when accepted
	}{
		"each in one step":        {"0.4.1", map[string]string{"0.4.1": "0.4.1", "0.5.0": "0.4.1", "0.6.0": "0.5.0"}, ""},
		"no earlier one":          {"0.9.0", nil, ""},
		"by a release between":    {"0.6.0", map[string]string{"0.4.1": "0.4.1", "0.5.2": "0.4.1", "0.6.0": "0.4.1"}, ""},
		"by two, one a step":      {"0.8.0", map[string]string{"0.4.1": "0.4.1", "0.6.0": "0.4.1", "0.8.0": "0.6.0"}, ""},
		"none converts 0.5":       {"0.6.0", map[string]string{"0.5.0": "0.4.1", "0.5.3": "0.4.1", "0.6.0": "0.6.0"}, none + "0.5.0, 0.5.3 has no way to 1.0.0, which converts data from 0.6.0 on"},
		"one of them is left":     {"0.6.0", map[string]string{"0.4.1": "0.4.1", "0.5.0": "0.4.1", "0.6.0": "0.5.0"}, ""},
		"nothing leads there":     {"0.6.0", map[string]string{"0.4.1": "0.4.1", "0.5.0": "0.4.1"}, "1.0.0 has to convert from 0.4.1 on, or a release below it that does, and that leads to it, has to be published first"},
		"one from before 0.4.1":   {"0.6.0", map[string]string{"0.3.0": "0.3.0", "0.4.0": "0.4.0", "0.6.0": "0.6.0"}, ""},
		"a later one leads there": {"0.6.0", map[string]string{"0.5.0": "0.4.1", "1.1.0": "0.4.1"}, none + "0.5.0 has no way"},
	} {
		dir := t.TempDir()
		for v, from := range c.earlier {
			in := releases.Declared(v, "")
			in.ConvertsFrom = from
			b, err := json.Marshal(in)
			if err == nil {
				err = os.WriteFile(filepath.Join(dir, v+".json"), b, 0o644)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		now := releases.Declared("1.0.0", "")
		now.ConvertsFrom = c.from
		earlier, err := earlierReleases(dir, "1.0.0")
		if err != nil {
			t.Fatal(err)
		}
		if err = checkWays(earlier, now); c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
}

// The check of a release folder refuses it so.
func TestCheckInfoRefusesAReleaseWithoutAWay(t *testing.T) {
	t.Cleanup(func() { declares = releases.Declared })
	declares = func(version, claude string) releases.Info {
		in := releases.Declared(version, claude)
		in.ConvertsFrom = "0.6.0"
		return in
	}
	dir := t.TempDir()
	for _, v := range []string{"0.6.0", "0.5.3"} {
		b, err := json.Marshal(releases.Declared(v, ""))
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, v+".json"), b, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	folder := releaseFolder(t)
	if code, _, e := call(t, nil, noKeys, "check-info", "--version", "1.2.3", "--dir", folder, "--earlier", dir); code != 0 {
		t.Errorf("by way of 0.6.0: exit %d, %q", code, e)
	}
	if err := os.Remove(filepath.Join(dir, "0.6.0.json")); err != nil {
		t.Fatal(err)
	}
	if code, _, e := call(t, nil, noKeys, "check-info", "--version", "1.2.3", "--dir", folder, "--earlier", dir); code != 1 || !strings.Contains(e, "the data of 0.5.3 has no way to 1.2.3") {
		t.Errorf("without it: exit %d, %q", code, e)
	}
}
