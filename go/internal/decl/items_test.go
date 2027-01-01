package decl

import (
	"encoding/json"
	"testing"
)

func TestOneItemStandsAsItIsAndSeveralAsAList(t *testing.T) {
	for given, want := range map[string]struct {
		n    int
		text string
	}{
		`"a"`:         {1, `"a"`},
		`["a"]`:       {1, `"a"`},
		`["a", "b"]`:  {2, `["a","b"]`},
		` {"a":[1]} `: {1, `{"a":[1]}`},
		`[["a","b"]]`: {1, `[["a","b"]]`},
		`[]`:          {0, `[]`},
		`null`:        {0, `[]`},
	} {
		var x struct{ Add Items }
		if err := json.Unmarshal([]byte(`{"add":`+given+`}`), &x); err != nil || len(x.Add) != want.n {
			t.Errorf("%s: %d items, %v", given, len(x.Add), err)
		}
		if x.Add == nil {
			x.Add = Items{}
		}
		b, err := json.Marshal(x.Add)
		if err != nil || string(b) != want.text {
			t.Errorf("%s is written %s, %v", given, b, err)
		}
	}
	if l := (Items{json.RawMessage(`"a"`), json.RawMessage(` ["b"]`)}).List(); string(l) != ` ["b"]` {
		t.Errorf("%s", l)
	}
}
