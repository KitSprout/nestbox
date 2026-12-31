package apicmd

import (
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/cli/console"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/textfmt"
)

// ByContract says whether the program that nestbox runs, which this is, belongs to an
// extension of the contract, by its manifest; false outside of one.
func ByContract(r *console.Run) bool {
	dir := environ(r, "NESTBOX_EXT_DIR")
	if dir == "" {
		return false
	}
	text, err := os.ReadFile(filepath.Join(dir, manifest.File))
	_, _, number := manifest.TakenUp(string(text))
	return err == nil && number > 1
}

// nextOf is the next step of a message as the texts take it.
func nextOf(n *envelope.Next) *extform.Next {
	if n == nil {
		return nil
	}
	out := &extform.Next{What: n.Action}
	if n.At != nil {
		out.At = &n.At.Time
	}
	return out
}

// step is what nestbox does next with a message, after what is said of its state.
func step(r *console.Run, n *envelope.Next) string {
	if n == nil {
		return ""
	}
	return ": " + nextOf(n).Says(r.Zone)
}

func sayStatus(r *console.Run, s *envelope.Status) {
	state := s.State
	if s.Reason != "" {
		state += " (" + strings.ReplaceAll(s.Reason, "_", " ") + ")"
	}
	answer := ""
	if s.ReplyID != "" {
		answer = ", answered with " + s.ReplyID
	}
	r.Say("%s is %s since %s%s%s.", s.MessageID, state, textfmt.Time(s.StateChangedAt.Time, r.Zone), answer, step(r, s.Next))
}

func sayList(r *console.Run, l *envelope.InboxListed) {
	if len(l.Rows) == 0 {
		r.Say("No messages.")
	}
	for _, x := range l.Rows {
		text := x.Excerpt
		if x.Title != "" {
			text = strings.TrimSuffix(x.Title+": "+text, ": ")
		}
		r.Say("%s  %s  %s  %s", x.ID, x.State, textfmt.Time(x.CreatedAt.Time, r.Zone), text)
	}
	if l.Truncated {
		r.Note("%d more; --limit 0 lists all.", l.Total-len(l.Rows))
	}
}

func sayMessage(r *console.Run, m *envelope.Message) {
	rows := [][2]string{{"ID", m.ID}, {"Kind", m.Kind}, {"State", m.State}}
	for _, f := range [][2]string{{"From", m.From}, {"To", m.To}, {"Title", m.Title}, {"Reply to", m.ReplyTo}, {"Labels", strings.Join(m.Labels, ", ")},
		{"Received", textfmt.Time(m.CreatedAt.Time, r.Zone)}} {
		if f[1] != "" {
			rows = append(rows, f)
		}
	}
	r.Prose().Entries(0, rows)
	if m.Text != "" {
		r.Prose().Blank()
		r.Prose().Verbatim(m.Text)
	}
}
