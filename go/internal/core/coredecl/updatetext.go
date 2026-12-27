package coredecl

import (
	"encoding/json"
	"strings"

	"nestbox/internal/decl"
)

// renderUpdateRun is the result of nestbox update run: one line, as every
// action's result, each part's sentence after the other, and the hint of
// where the outcome shows.
func renderUpdateRun(data json.RawMessage, out decl.Out) error {
	var u struct {
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(data, &u); err != nil {
		return err
	}
	var parts []string
	for _, p := range u.Parts {
		if t := strings.TrimSuffix(strings.Join(strings.Fields(p.Text), " "), "."); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) == 0 {
		out.Line(0, 0, "Nothing to check.")
		return nil
	}
	out.Line(0, 2, strings.Join(parts, "; ")+".")
	out.Do(decl.Hint{Text: "Next: {do}", Command: "update"})
	return nil
}
