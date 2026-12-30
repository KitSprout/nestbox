package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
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
	opUpdateShow  = "update_show"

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
	Statement    string    `json:"statement"`
	Ask          bool      `json:"ask"`
	Yes          bool      `json:"yes"`
	Expires      time.Time `json:"expires_at"`
	NeedsConfirm bool      `json:"needs_confirmation"`
	Outcome      string    `json:"outcome"`
	Source       string    `json:"source"`
	Created      time.Time `json:"created_at"`
	raw          json.RawMessage
}

// stateReply is a change's recorded state.
type stateReply struct {
	ID       string    `json:"id"`
	State    string    `json:"state"`
	Reason   string    `json:"reason"`
	Expires  time.Time `json:"expires_at"`
	Failures int       `json:"failures"`
	Stopped  bool      `json:"stopped"`
	Outcome  string    `json:"outcome"`
	Stuck    bool      `json:"stuck"`
	WaitsFor string    `json:"waits_for"`
}

// record is one recorded change.
type record struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Target      string    `json:"target"`
	Folder      string    `json:"folder"`
	What        string    `json:"what"`
	State       string    `json:"state"`
	Reason      string    `json:"reason"`
	Statement   string    `json:"statement"`
	AskedBy     string    `json:"asked_by"`
	ConfirmedBy string    `json:"confirmed_by"`
	Created     time.Time `json:"created_at"`
	Decided     time.Time `json:"decided_at"`
	Applied     time.Time `json:"applied_at"`
	RevertOf    string    `json:"revert_of"`
	RevertedBy  string    `json:"reverted_by"`
	Output      string    `json:"output"`
	Diff        string    `json:"diff"`
	Replaces    []string  `json:"replaces"`
	More        string    `json:"more"`
	Expires     time.Time `json:"expires_at"`
}

// builtin gives the text of the replies of the operations the command line
// itself knows: the recorded changes, and the update state.
var builtin = map[string]func(data json.RawMessage, out decl.Out, zone *time.Location) error{
	"changes_show":   renderRecord,
	"changes_status": renderState,
	opUpdateShow:     renderUpdate,
}

// renderRecord is nestbox changes show: one change as Label: value lines,
// the labels the list's columns, and after an empty line the text that a yes is
// asked for, the files it replaces where that text names the first ones alone, and
// the lines that change in a file.
func renderRecord(data json.RawMessage, out decl.Out, zone *time.Location) error {
	var c record
	if err := json.Unmarshal(data, &c); err != nil {
		return err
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
	rows = append(rows, [2]string{"Folder", c.Folder}, [2]string{"Description", c.What})
	optional := func(label, v string) {
		if v != "" {
			rows = append(rows, [2]string{label, v})
		}
	}
	optional("From", out.Address(callerName(c.AskedBy)))
	optional("Created", textfmt.Time(c.Created, zone))
	decider := "Confirmed by"
	if c.State == "rejected" {
		decider = "Rejected by"
	}
	optional(decider, out.Address(callerName(c.ConfirmedBy)))
	optional("Decided", textfmt.Time(c.Decided, zone))
	optional("Applied", textfmt.Time(c.Applied, zone))
	optional("Reverts", c.RevertOf)
	optional("Reverted by", c.RevertedBy)
	optional("Output", c.Output)
	out.Fields(rows)
	if c.Statement != "" {
		out.Blank()
		out.Verbatim(c.Statement)
	}
	if !allNamed(c.Replaces, c.Statement) {
		out.Blank()
		out.Verbatim(fmt.Sprintf("All %d files replaced:", len(c.Replaces)))
		for _, p := range c.Replaces {
			out.Verbatim("  " + homePath(p))
		}
	}
	for _, more := range []string{c.More, c.Diff} {
		if more != "" {
			out.Blank()
			out.Verbatim(more)
		}
	}
	return nil
}

// allNamed says whether a change's text names every one of the files that it replaces.
func allNamed(files []string, text string) bool {
	text += "\n"
	return !slices.ContainsFunc(files, func(p string) bool {
		// A name can begin as another one does; what it is follows in brackets.
		return !strings.Contains(text, ": "+homePath(p)+"\n") && !strings.Contains(text, ": "+homePath(p)+" (")
	})
}

// homePath is a path on its line as a change's text has it, the home folder as ~.
func homePath(p string) string {
	home, _ := os.UserHomeDir()
	return oneLine(textfmt.HomePath(p, home))
}

// callerName names a change's caller as recorded ("terminal (pid 7)",
// "tool of session <id> in <folder>") for a reader: the session's address
// when known, else the session by its id; a terminal is
// "terminal".
func callerName(by string) string {
	switch {
	case strings.HasPrefix(by, "terminal") && strings.HasSuffix(by, ", by --yes"):
		return "terminal, by --yes"
	case strings.HasPrefix(by, "terminal"):
		return "terminal"
	}
	if strings.Contains(by, "_") && !strings.ContainsAny(by, "/ ") {
		return "session " + by // the id of one whose address is not known
	}
	return by
}

func renderState(data json.RawMessage, out decl.Out, zone *time.Location) error {
	var s stateReply
	if err := json.Unmarshal(data, &s); err != nil {
		return err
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
		if s.WaitsFor != "" {
			return s.ID + ": confirmed; it " + oneLine(s.Reason) + "."
		}
		line := s.ID + ": confirmed, applying." + retries(s.Failures)
		if s.Reason != "" {
			line += " Reason: " + strings.TrimSuffix(oneLine(s.Reason), ".") + "."
		}
		return line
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
