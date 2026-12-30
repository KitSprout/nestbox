package form

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"nestbox/internal/extform"
	"nestbox/internal/textfmt"
)

// said is what a list says of a word of its column NEXT, or of its state: the word, and
// the line below the table, in two sentences.
type said struct{ word, means, todo string }

func (s said) line() string { return s.word + ": " + strings.TrimSpace(s.means+" "+s.todo) }

// reasons are why nobody has an unread message, by the word that JSON has.
var reasons = map[string]said{
	"needs_session":  {"needs session", "no session is named for it.", "Ask for it in the session that should take it."},
	"session_gone":   {"session gone", "its session is archived or has ended.", "Ask for it in another session."},
	"put_off":        {"put off", "you chose Later.", "Ask for it in its session."},
	"open_failed":    {"open failed", "no new session could be opened.", "Ask for it in any session."},
	"broken_off":     {"broken off", "its turn ended early; part of it may be done.", "Ask in its session, or in another if it is archived."},
	"maybe_received": {"maybe received", "it was sent, but its session did not report it.", "Ask there."},
}

// steps are those that need words. The others are plain from the column.
var steps = map[string]said{
	extform.NextOtherAccount: {"other account", "its session belongs to another account.", "It comes in once that account is in use."},
	extform.NextNeedsRestart: {"needs restart", "its folder runs under another account.", ""},
	extform.NextYourAnswer:   {"your answer", "its session waits for an answer from you.", "Then it comes in."},
	extform.NextWhenOpen:     {"when open", "its session is not open.", "It comes in once it is."},
	extform.NextKeptOut:      {"kept out", "Claude Code's setting crossSessionInbound lets nothing begin a turn in its folder.", ""},
	extform.NextManual:       {"manual", "comes in only when you ask for it.", ""},
}

const reasonWaiting = "waiting"

// NextWords are the words of the column NEXT, for a step and for a reason there is none.
func NextWords() map[string]string {
	out := map[string]string{extform.NextTurn: "next turn", extform.NextNow: "now", extform.NextAt: "at", extform.NextSession: "new session"}
	for _, words := range []map[string]said{reasons, steps} {
		for name, s := range words {
			out[name] = s.word
		}
	}
	return out
}

// belowRow is what the lines under the list are made of, as the list's JSON has it.
type belowRow struct {
	ID, State, To string
	Session       *string
	Unclaimed     *Unclaimed
	ChangedAt     time.Time `json:"state_changed_at"`
	Next          *struct{ Action string }
}

// Below are the lines under the list: one for each word in it that says what a message
// waits for, however many have it.
func Below(rows []map[string]json.RawMessage) []string {
	var list []belowRow
	b, err := json.Marshal(rows)
	if err != nil || json.Unmarshal(b, &list) != nil {
		return nil
	}
	found, folders := map[string]bool{}, map[string]bool{}
	var long time.Duration
	failed := ""
	for _, r := range list {
		switch u := r.Unclaimed; {
		case r.State == StateFailed:
			if failed == "" {
				failed = r.ID
			}
		case r.Next == nil && u != nil:
			found[u.Reason] = true
		case r.Next != nil:
			found[r.Next.Action] = true
			if r.Next.Action == extform.NextNeedsRestart {
				folders[folderOf(r)] = true
			}
			if u != nil && u.Reason == reasonWaiting && r.Next.Action != extform.NextManual {
				found[reasonWaiting], long = true, max(long, u.Since.Sub(r.ChangedAt))
			}
		}
	}
	var out []string
	for _, words := range []struct {
		of    map[string]said
		order []string
	}{{reasons, []string{"needs_session", "session_gone", "put_off", "open_failed", "broken_off", "maybe_received"}},
		{steps, []string{extform.NextOtherAccount, extform.NextNeedsRestart, extform.NextYourAnswer, extform.NextWhenOpen, extform.NextKeptOut, extform.NextManual}}} {
		for _, name := range words.order {
			if !found[name] {
				continue
			}
			line := words.of[name].line()
			if name == extform.NextNeedsRestart {
				of := "--all"
				if names := slices.Collect(maps.Keys(folders)); len(names) == 1 && names[0] != "" {
					of = names[0]
				}
				line += " Run 'nestbox restart " + of + "'."
			}
			out = append(out, line)
		}
	}
	if found[reasonWaiting] {
		out = append(out, "unclaimed: waiting for more than "+span(long)+". It still comes in as NEXT says.")
	}
	if failed != "" {
		out = append(out, "failed: it could not be delivered. 'nestbox inbox read "+failed+"' says why.")
	}
	return out
}

// folderOf is the folder of a message, or of the session that it waits for.
func folderOf(r belowRow) string {
	at := r.To
	if r.Session != nil && strings.Contains(*r.Session, "/") {
		at = *r.Session
	}
	if parts := strings.Split(at, "/"); len(parts) > 1 {
		return parts[1]
	}
	return at
}

func span(d time.Duration) string {
	d = d.Round(time.Minute)
	switch {
	case d%time.Hour == 0 && d == time.Hour:
		return "1 hour"
	case d%time.Hour == 0:
		return fmt.Sprintf("%d hours", d/time.Hour)
	case d == time.Minute:
		return "1 minute"
	case d < time.Hour:
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return textfmt.Measured(d)
}

// Offer is what a session is to put to the user for messages that it does not have;
// hand says that it was opened by hand and cannot take one. looked are who looked
// at them before.
func Offer(hand bool, looked []string) string {
	out := "Offer the user in the same reply what can be done with a message that is not this session's: handle it here (inbox_claim), " +
		"mark it read (inbox_mark), or leave it."
	if hand {
		out = "Offer the user in the same reply what can be done with it: mark it read (inbox_mark), or leave it for a session that nestbox started."
	}
	if len(looked) > 0 {
		out += " Looked at before: " + strings.Join(looked, "; ") + "."
	}
	return out
}

// OfferOf is the offer that the answer to a session's list or read ends with.
func OfferOf(reply json.RawMessage) string {
	var r struct{ Offer string }
	_ = json.Unmarshal(reply, &r)
	return r.Offer
}
