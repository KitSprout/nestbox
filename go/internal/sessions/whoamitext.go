package sessions

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// renderWhoami is a session's identity as label and value, whole: what other
// tools take of it can be handed back as it stands.
func renderWhoami(reply json.RawMessage, out decl.Out) error {
	var r Identity
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	text := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	context := ""
	if u := r.Context; u != nil {
		context = textfmt.Count(u.UsedTokens)
		if u.Percent != nil {
			context += " (" + strconv.FormatFloat(*u.Percent, 'f', -1, 64) + "%)"
		}
	}
	now := r.Now
	if t, err := time.Parse(time.RFC3339, r.Now); err == nil {
		now = t.Format("Monday 2006-01-02 15:04:05")
	}
	out.Fields([][2]string{{"Address", text(r.Address)}, {"ID", r.ID}, {"Title", text(r.Title)}, {"Host", r.Host}, {"Folder", r.Folder},
		{"Model", text(r.Model)}, {"Started", textfmt.Time(r.StartedAt, time.Local)}, {"Turns", strconv.Itoa(r.Turns)}, {"Context", context},
		{"Transcript", text(r.TranscriptPath)}, {"Host time", strings.TrimSpace(fmt.Sprintf("%s %s %s", now, r.UTCOffset, r.TimeZone))}})
	return nil
}
