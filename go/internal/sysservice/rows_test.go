package sysservice

import (
	"reflect"
	"strings"
	"testing"
)

func TestTheRowOfABootFileNamesItsPath(t *testing.T) {
	row := BootFileRow("/etc/x/nestbox.plist")
	if row != "bootfile:/etc/x/nestbox.plist" {
		t.Errorf("row %q", row)
	}
	path, ok := BootFilePath(row)
	if !ok || path != "/etc/x/nestbox.plist" {
		t.Errorf("path %q, %v", path, ok)
	}
	if _, ok := BootFilePath("service:spec"); ok {
		t.Error("another row was read as a boot file")
	}
}

func TestTheSpecRoundTripsThroughItsRow(t *testing.T) {
	spec := Spec{Exe: "/d/nestbox/bin/nestbox", Env: map[string]string{"PATH": "/usr/bin", "XDG_DATA_HOME": "/x"}, User: "u"}
	text, err := EncodeSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "\n") {
		t.Errorf("the row is not one line: %q", text)
	}
	got, err := DecodeSpec(text)
	if err != nil || !reflect.DeepEqual(got, spec) {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := DecodeSpec("not json"); err == nil {
		t.Error("a damaged row was accepted")
	}
}

// Every version so far writes the record with the program, its environment and the
// account; anything else is of a later one, and what it holds is named without the
// environment, which can hold a secret.
func TestARecordOfALaterVersionIsTold(t *testing.T) {
	t.Parallel()
	for text, found := range map[string]string{
		`{"exe":"/x/nestbox"}`: "",
		`{"exe":"/x/nestbox","env":{"PATH":"/bin"},"user":"tester"}`: "",
		`{"run":"on-demand","env":{"KEY":"s3cret"}}`:                 `"on-demand"`,
		`{"exe":"/x/nestbox","env":{"KEY":"s3cret"},"mode":[1]}`:     `"mode"`,
		`{"env":{"KEY":"s3cret"}}`:                                   "it names no program",
		`{"exe":"/x/nestbox","env":"KEY=s3cret"}`:                    "its parts cannot be read",
		`null`:                                "it names no program",
		``:                                    "its parts cannot be read",
		`KEY=s3cret`:                          "its parts cannot be read",
		`[{"KEY":"s3cret"}]`:                  "its parts cannot be read",
		`{"env":{"KEY":"s3cr`:                 "its parts cannot be read",
		`{"run":"KEY=s3cret"}`:                `"run"`,
		`{"KEY=s3cret":1,"exe":"/x/nestbox"}`: "its parts cannot be read",
	} {
		if got, known := KnownSpec(text); got != found || known != (found == "") {
			t.Errorf("%s: %s, %v; want %s", text, got, known, found)
		}
	}
	text, err := EncodeSpec(Spec{Exe: "/x/nestbox", Env: map[string]string{"PATH": "/bin"}, User: "tester"})
	if _, known := KnownSpec(text); err != nil || !known {
		t.Errorf("what this version writes is not known: %s, %v", text, err)
	}
}
