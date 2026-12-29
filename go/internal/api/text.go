package api

import (
	"encoding/json"
	"unicode/utf8"
)

// Text is a text of the system's, which need not be UTF-8: a path, an argument. In
// JSON it is a text, and one that is no UTF-8 an object with its bytes.
type Text string

type textBytes struct {
	Bytes []byte `json:"bytes"`
}

func (t Text) MarshalJSON() ([]byte, error) {
	if utf8.ValidString(string(t)) {
		return json.Marshal(string(t))
	}
	return json.Marshal(textBytes{[]byte(t)})
}

func (t *Text) UnmarshalJSON(b []byte) error {
	var s string
	err := json.Unmarshal(b, &s)
	if err != nil {
		var raw textBytes
		if json.Unmarshal(b, &raw) != nil {
			return err
		}
		s = string(raw.Bytes)
	}
	*t = Text(s)
	return nil
}

func Texts(in []string) []Text {
	out := make([]Text, len(in))
	for i, s := range in {
		out[i] = Text(s)
	}
	return out
}

func Plain(in []Text) []string {
	out := make([]string, len(in))
	for i, t := range in {
		out[i] = string(t)
	}
	return out
}
