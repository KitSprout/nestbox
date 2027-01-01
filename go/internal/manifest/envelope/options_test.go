package envelope

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Each sample of a request, given as options and as an object, is the envelope itself.
func TestEverySampleOfARequestIsTheSameByOptionsAndAsAnObject(t *testing.T) {
	seen := map[string]bool{}
	for name, want := range samples() {
		typ := typeOf(want.Type)
		if !typ.Request() && typ.Name != TypeAck.Name {
			continue
		}
		seen[typ.Name] = true
		line, err := Encode(want)
		if err != nil {
			t.Fatal(err)
		}
		if got, _, refused := FromObject(typ.Name, "made", line); refused != nil || !reflect.DeepEqual(got, decodeSample(t, line)) {
			t.Errorf("%s as an object: %+v, %v", name, got, refused)
		}
		given := map[string][]string{}
		if ownID(typ) {
			given["id"] = []string{want.ID}
		}
		for field, raw := range fieldsOf(t, line) {
			var list []string
			switch text, isText := asString(raw); {
			case isText:
				given[commandWord(field)] = []string{"an earlier one", text}
			case asStrings(raw, &list):
				given[strings.TrimSuffix(commandWord(field), "s")] = list // --label, once for each
			default:
				given[commandWord(field)] = []string{string(raw)}
			}
		}
		if got, _, refused := FromOptions(typ.Name, want.ID, given); refused != nil || !reflect.DeepEqual(got, decodeSample(t, line)) {
			t.Errorf("%s by options %v: %+v, %v", name, given, got, refused)
		}
	}
	for _, typ := range Types {
		if typ.Request() && !seen[typ.Name] {
			t.Errorf("no sample of %s", typ.Name)
		}
	}
}

func TestARequestOfTheCommandLineThatIsWrongIsRefusedByItsField(t *testing.T) {
	long := `{"outcome":"done","id":"x","reason":"` + strings.Repeat("a", ChannelLineMax) + `"}`
	for name, c := range map[string]struct{ typ, object, want string }{
		"nothing":            {"ack", "", "there is none"},
		"no object":          {"ack", "[1]", "there is none"},
		"half of one":        {"ack", `{"id":"x"`, "it ends in the middle"},
		"two of a name":      {"ack", `{"id":"x","id":"y","outcome":"done"}`, "id stands twice"},
		"two deep in it":     {"targets", `{"scheme":"person","targets":[{"name":"a","name":"b"}]}`, "targets[0].name stands twice"},
		"no text":            {"ack", "{\"id\":\"x\",\"outcome\":\"done\",\"reason\":\"\xff\"}", "UTF-8"},
		"too much":           {"ack", long, "longer than 1048576 bytes"},
		"a field missing":    {"ack", `{"id":"x"}`, "outcome is missing"},
		"no id":              {"ack", `{"outcome":"done"}`, "id is missing"},
		"another value":      {"ack", `{"id":"x","outcome":"fine"}`, `outcome is "fine", which is none of done, later, failed`},
		"a name not known":   {"ack", `{"id":"x","outcome":"done","colour":"red"}`, ""},
		"its own type wrong": {"ack", `{"id":"x","outcome":"done","type":"send","protocol":9}`, ""},
	} {
		_, _, refused := FromObject(c.typ, "made", []byte(c.object))
		switch {
		case c.want == "" && refused != nil:
			t.Errorf("%s: refused, %s", name, refused.Message)
		case c.want != "" && (refused == nil || refused.Code != BadArguments || !strings.Contains(refused.Message, c.want)):
			t.Errorf("%s: %+v, want %q", name, refused, c.want)
		}
	}
	for name, c := range map[string]struct {
		given map[string][]string
		want  string
	}{
		"a number that is none": {map[string][]string{"limit": {"many"}}, "limit must be a whole number"},
		"over the most":         {map[string][]string{"limit": {"33"}}, "limit is 33, more than 32"},
		"no duration":           {map[string][]string{"wait": {"soon"}}, "wait: \"soon\" is not a duration"},
		"no text":               {map[string][]string{"wait": {"\xff"}}, "wait is not text in UTF-8"},
	} {
		if _, _, refused := FromOptions("poll", "made", c.given); refused == nil || refused.Code != BadArguments || !strings.Contains(refused.Message, c.want) {
			t.Errorf("%s: %+v, want %q", name, refused, c.want)
		}
	}
	e, _, refused := FromOptions("poll", "made", nil)
	if refused != nil || e.ID != "made" || e.Body.(*Poll).Limit != nil {
		t.Errorf("without any: %+v, %v", e, refused)
	}
	e, _, refused = FromOptions("poll", "made", map[string][]string{"wait": {"30s"}, "limit": {"5"}})
	if b := e.Body.(*Poll); refused != nil || time.Duration(*b.Wait) != 30*time.Second || *b.Limit != 5 {
		t.Errorf("with two: %+v, %v", e.Body, refused)
	}
}

func decodeSample(t *testing.T, line []byte) Envelope {
	t.Helper()
	e, refused := Decode(line)
	if refused != nil {
		t.Fatal(refused.Message)
	}
	return e
}

// fieldsOf are the fields of a line beside its head.
func fieldsOf(t *testing.T, line []byte) map[string]json.RawMessage {
	t.Helper()
	var out map[string]json.RawMessage
	if err := json.Unmarshal(line, &out); err != nil {
		t.Fatal(err)
	}
	for _, own := range []string{"protocol", "type", "id"} {
		delete(out, own)
	}
	return out
}

func asString(raw json.RawMessage) (s string, ok bool) {
	ok = json.Unmarshal(raw, &s) == nil
	return s, ok
}

func asStrings(raw json.RawMessage, to *[]string) bool {
	return json.Unmarshal(raw, to) == nil && len(*to) > 0
}
