package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// renderJSON prints a reply as indented JSON: the fallback renderer of a
// command that declares none.
func renderJSON(reply json.RawMessage, out decl.Out) error {
	var v any
	if err := json.Unmarshal(reply, &v); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	out.Verbatim(string(b))
	return nil
}

// declaredKeys lists the settings keys every module declares, in the order of
// the declarations, for the commands that run without a warden.
func declaredKeys(decls []*decl.Decl) json.RawMessage {
	rows := []decl.KeyRow{}
	for _, d := range decls {
		for _, k := range d.Keys() {
			rows = append(rows, decl.KeyRow{Name: k.Name(), Default: k.Default(), Scope: k.Scope().String(),
				Confirmation: k.Confirm().String(), Effect: k.Effect().String(), Description: k.Doc(), Reserved: k.Reserved()})
		}
	}
	b, _ := json.Marshal(decl.KeysForm{Keys: rows})
	return b
}

// Operation names the command line acts on itself: the confirmation of a
// change by a yes at a terminal.
const (
	opVersionShow = "version_show"

	opConfirm = "changes_confirm"
	opReject  = "changes_reject"
	opDisplay = "changes_statement"
	opStatus  = "changes_status"
)

// proposed is the reply of an operation that makes a change, or shows one to
// be confirmed.
type proposed struct {
	ID           string    `json:"id"`
	State        string    `json:"state"`
	Description  string    `json:"description"`
	Statement    string    `json:"statement"`
	Ask          bool      `json:"ask"`
	Yes          bool      `json:"yes"`
	Expires      time.Time `json:"expires_at"`
	NeedsConfirm bool      `json:"needs_confirmation"`
	AtOnce       bool      `json:"applied_at_once"`
	Outcome      string    `json:"outcome"`
	Source       string    `json:"source"`
	Created      time.Time `json:"created_at"`
}

// stateReply is a change's recorded state.
type stateReply struct {
	ID       string    `json:"id"`
	State    string    `json:"state"`
	Reason   string    `json:"reason"`
	Expires  time.Time `json:"expires_at"`
	Failures int       `json:"failures"`
	Stopped  bool      `json:"stopped"`
	Steps    string    `json:"steps"`
	Outcome  string    `json:"outcome"`
}

// record is one recorded change.
type record struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	Folder      string `json:"folder"`
	What        string `json:"what"`
	State       string `json:"state"`
	Reason      string `json:"reason"`
	Description string `json:"description"`
	Source      string `json:"source"`
	AskedBy     string `json:"asked_by"`
	ConfirmedBy string `json:"confirmed_by"`
	// ConfirmedByAddress is the deciding session's address, when known.
	ConfirmedByAddress string    `json:"confirmed_by_address"`
	Created            time.Time `json:"created_at"`
	Decided            time.Time `json:"decided_at"`
	Applied            time.Time `json:"applied_at"`
	Old                string    `json:"old"`
	New                string    `json:"new"`
	RevertOf           string    `json:"revert_of"`
	RevertedBy         string    `json:"reverted_by"`
	Expires            time.Time `json:"expires_at"`
}

// builtin gives the text of the replies of the operations the command line
// itself knows: the recorded changes, and the update state.
var builtin = map[string]func(data json.RawMessage, out decl.Out, zone *time.Location) error{
	"changes_show":   renderRecord,
	"changes_status": renderState,
	"changes_reject": renderRejected,
	opVersionShow:    renderUpdate,
	"update_run":     renderUpdateRun,
}

// renderRecord is nestbox changes show: one change as Label: value lines,
// the labels the list's columns and what the change's confirmation states
// (when it takes effect, whether other sessions' messages were read);
// a line of the description that is none of these follows after an empty
// line.
func renderRecord(data json.RawMessage, out decl.Out, zone *time.Location) error {
	var c record
	if err := json.Unmarshal(data, &c); err != nil {
		return err
	}
	parts := describedParts(c.Description)
	what := c.What
	if what == "" {
		what = parts.change
	}
	from := c.Source
	if from == "" {
		from = parts.source
	}
	if from == "" {
		from = callerName(c.AskedBy, "")
	}
	rows := [][2]string{{"ID", c.ID}, {"State", c.State}}
	if c.State == "pending" {
		expires := "never"
		if !c.Expires.IsZero() {
			expires = textfmt.Time(c.Expires, zone)
		}
		rows = append(rows, [2]string{"Expires", expires})
	}
	if c.Reason != "" {
		rows = append(rows, [2]string{"Reason", oneLine(c.Reason)})
	}
	rows = append(rows, [2]string{"Folder", c.Folder}, [2]string{"Description", what})
	optional := func(label, v string) {
		if v != "" {
			rows = append(rows, [2]string{label, v})
		}
	}
	optional("Takes effect", parts.timing)
	optional("From", from)
	optional("Created", textfmt.Time(c.Created, zone))
	optional("Other messages read", parts.otherRead)
	decider := "Confirmed by"
	if c.State == "rejected" {
		decider = "Rejected by"
	}
	optional(decider, callerName(c.ConfirmedBy, c.ConfirmedByAddress))
	optional("Decided", textfmt.Time(c.Decided, zone))
	optional("Applied", textfmt.Time(c.Applied, zone))
	if parts.change == "" {
		// Only a description that does not say the change gives its values.
		optional("Old value", c.Old)
		optional("New value", c.New)
	}
	optional("Reverts", c.RevertOf)
	optional("Reverted by", c.RevertedBy)
	out.Fields(rows)
	if len(parts.notes) > 0 {
		out.Blank()
		out.Verbatim(strings.Join(parts.notes, "\n"))
	}
	return nil
}

// callerName names a change's caller as recorded ("terminal (pid 7)",
// "tool of session <id> in <folder>") for a reader: the session's address
// when known, else the session by its id and folder; a terminal is
// "terminal".
func callerName(by, address string) string {
	switch {
	case address != "":
		return address
	case strings.HasPrefix(by, "terminal") && strings.HasSuffix(by, ", by --yes"):
		return "terminal, by --yes"
	case strings.HasPrefix(by, "terminal"):
		return "terminal"
	}
	if _, rest, ok := strings.Cut(by, " of session "); ok {
		return "session " + rest
	}
	return by
}

// described are the parts of a change's description, which states the
// change in lines "Label: value" and may hold other lines (a diff, a note).
type described struct {
	change, target, source, timing, otherRead string
	notes                                     []string
}

// otherReadLabel starts the description's line that says whether the turn
// that asked read other sessions' messages.
const otherReadLabel = "Read other sessions' messages in the turn that asked: "

func describedParts(desc string) described {
	var d described
	for _, l := range strings.Split(strings.TrimRight(desc, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "Change: "):
			d.change = strings.TrimPrefix(l, "Change: ")
		case strings.HasPrefix(l, "Target: "):
			d.target = strings.TrimPrefix(l, "Target: ")
		case strings.HasPrefix(l, "Source: "):
			d.source = strings.TrimPrefix(l, "Source: ")
		case strings.HasPrefix(l, "Takes effect: "):
			d.timing = strings.TrimPrefix(l, "Takes effect: ")
		case strings.HasPrefix(l, otherReadLabel):
			d.otherRead = strings.TrimPrefix(l, otherReadLabel)
		case strings.HasPrefix(l, "Change ") || l == "":
		default:
			d.notes = append(d.notes, l)
		}
	}
	return d
}

func renderState(data json.RawMessage, out decl.Out, zone *time.Location) error {
	var s stateReply
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	out.Line(0, 4, stateLine(s, zone))
	return nil
}

func renderRejected(data json.RawMessage, out decl.Out, zone *time.Location) error {
	var s stateReply
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if s.State == "rejected" && s.Stopped {
		steps := s.Steps
		if steps == "" {
			steps = "none"
		}
		out.Line(0, 4, fmt.Sprintf("Stopped: change %s; steps already made: %s.", s.ID, steps))
		return nil
	}
	if s.State == "rejected" {
		if s.Outcome == "" {
			s.Outcome = "Rejected; nothing is changed."
		}
		out.Line(0, 4, s.Outcome)
		return nil
	}
	out.Line(0, 4, stateLine(s, zone))
	return nil
}

// updateRow is a part of the update reply as a row of the update table.
type updateRow struct {
	Program   string    `json:"program"`
	Version   string    `json:"version"`
	Channel   string    `json:"channel"`
	Mode      string    `json:"mode"`
	LastCheck time.Time `json:"last_check"`
	State     string    `json:"state"`
}

// renderUpdate is nestbox update: a table of the programs, then the
// sentence of a part that has no row.
func renderUpdate(data json.RawMessage, out decl.Out, zone *time.Location) error {
	var u struct {
		Parts []struct {
			Text string     `json:"text"`
			Row  *updateRow `json:"row"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(data, &u); err != nil {
		return err
	}
	if len(u.Parts) == 0 {
		out.Line(0, 0, "Nothing to report.")
		return nil
	}
	var rows [][]string
	var other []string
	for _, p := range u.Parts {
		if p.Row == nil {
			other = append(other, strings.TrimRight(p.Text, "\n"))
			continue
		}
		rows = append(rows, []string{p.Row.Program, p.Row.Version, p.Row.Channel, p.Row.Mode, textfmt.Time(p.Row.LastCheck, zone), p.Row.State})
	}
	if len(rows) > 0 {
		out.GridKeys([]string{"PROGRAM", "VERSION", "CHANNEL", "MODE", "LAST CHECK", "STATE"}, rows, 0, 4)
		if len(other) > 0 {
			out.Blank()
		}
	}
	for _, t := range other {
		out.Line(0, 2, t)
	}
	return nil
}

// renderUpdateRun is the result of nestbox update run: one line, as every
// action's result, each part's sentence after the other, and the hint of
// where the outcome shows.
func renderUpdateRun(data json.RawMessage, out decl.Out, _ *time.Location) error {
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
		if t := strings.TrimSuffix(oneLine(p.Text), "."); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) == 0 {
		out.Line(0, 0, "Nothing to check.")
		return nil
	}
	out.Line(0, 2, strings.Join(parts, "; ")+".")
	out.Hint("Next: nestbox update")
	return nil
}

// stateLine is nestbox changes show's line for a change: what the warden
// recorded and nothing more. A state this build does not know is named as it
// is, since formats only grow.
func stateLine(s stateReply, zone *time.Location) string {
	reason := ""
	if s.Reason != "" {
		reason = ": " + oneLine(s.Reason)
	}
	switch s.State {
	case "pending":
		due := "does not expire"
		if !s.Expires.IsZero() {
			due = "expires " + textfmt.Time(s.Expires, zone)
		}
		return fmt.Sprintf("%s: pending, %s. To confirm: nestbox changes confirm %s; to reject: nestbox changes reject %s.",
			s.ID, due, s.ID, s.ID)
	case "applying":
		return s.ID + ": confirmed, applying." + retries(s.Failures) + reason
	case "applied":
		return s.ID + ": applied."
	case "failed":
		return s.ID + ": failed" + reason
	case "rejected":
		if s.Stopped {
			return s.ID + ": rejected while applying; steps already made stay."
		}
		return s.ID + ": rejected, not applied."
	case "expired":
		return s.ID + ": expired, not applied."
	case "superseded":
		return s.ID + ": superseded, not applied" + reason
	}
	return s.ID + ": " + s.State
}

func retries(failures int) string {
	switch failures {
	case 0:
		return ""
	case 1:
		return " It failed once and is retried."
	}
	return fmt.Sprintf(" It failed %d times and is retried.", failures)
}

// oneLine folds line breaks so a recorded reason stays on one line.
func oneLine(s string) string {
	var parts []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			parts = append(parts, l)
		}
	}
	return strings.Join(parts, " ")
}

// updateFields is the JSON form of the update answers: each module's fields
// under its key, not the sentences the text form prints. A part that has no
// fields (a check just started) gives its sentence as "message".
func updateFields(data json.RawMessage) json.RawMessage {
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
