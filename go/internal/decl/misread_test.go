package decl

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestWhatAFieldTakesIsSaidInWords(t *testing.T) {
	for in, want := range map[string]string{
		`{"name":4}`:         "name takes a text, not a number",
		`{"name":true}`:      "name takes a text, not true or false",
		`{"name":{"a":1}}`:   "name takes a text, not an object",
		`{"on":"true"}`:      "on takes true or false, not a text",
		`{"size":"4"}`:       "size takes a whole number, not a text",
		`{"size":4.5}`:       "size takes a whole number, not 4.5",
		`{"list":"a"}`:       "list takes a list, not a text",
		`{"in":["a"]}`:       "in takes an object with its fields, not a list",
		`{"in":{"name":[]}}`: "in.name takes a text, not a list",
		`"{}"`:               "it takes an object with its fields, not a text",
	} {
		var v struct {
			Name string   `json:"name"`
			On   bool     `json:"on"`
			Size int      `json:"size"`
			List []string `json:"list"`
			In   struct {
				Name string `json:"name"`
			} `json:"in"`
		}
		if got, ok := Misread(json.Unmarshal([]byte(in), &v)); !ok || got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	if got, ok := Misread(errors.New("x")); ok {
		t.Errorf("another error: %q", got)
	}
}
