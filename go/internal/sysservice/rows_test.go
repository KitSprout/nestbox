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
