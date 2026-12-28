package api

import "encoding/json"

// UpdateFields is the JSON form of the update answers: each module's fields
// under its key, not the sentences the text form prints. A part that has no
// fields (a check just started) gives its sentence as "message".
func UpdateFields(data json.RawMessage) json.RawMessage {
	var u struct {
		Parts []struct {
			Module string          `json:"module"`
			Text   string          `json:"text"`
			Key    string          `json:"key"`
			State  json.RawMessage `json:"state"`
		} `json:"parts"`
	}
	if json.Unmarshal(data, &u) != nil {
		return data
	}
	out := map[string]json.RawMessage{}
	for _, p := range u.Parts {
		key := p.Key
		if key == "" {
			key = p.Module
		}
		if len(p.State) > 0 {
			out[key] = p.State
			continue
		}
		b, _ := json.Marshal(map[string]string{"message": p.Text})
		out[key] = b
	}
	b, err := json.Marshal(out)
	if err != nil {
		return data
	}
	return b
}
