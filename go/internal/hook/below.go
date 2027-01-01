package hook

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"nestbox/internal/logx"
)

// forUser is what the user is shown and Claude is not given: the messages that came in, a
// line for more of them, and what a notice tells.
type forUser struct {
	Messages []string
	More     string
	Text     string
}

func (f forUser) empty() bool { return len(f.Messages) == 0 && f.Text == "" }

// noticeArgs are the arguments of OpNotice; Piece says which part of a text it is.
type noticeArgs struct {
	Event string `json:"event"`
	ID    string `json:"id"`
	Piece string `json:"piece,omitempty"`
}

// notice asks for what the user is shown at the event; any failure gives nothing.
func (w *warden) notice(ctx context.Context, event, cid, piece string) (f forUser) {
	resp, code := w.call(ctx, OpNotice, cid, noticeArgs{Event: event, ID: cid, Piece: piece})
	if code != "" || resp.DecodeData(&f) != nil {
		return forUser{}
	}
	return f
}

// atEnd is what stands at the end of a turn, as plain text, in a row that is folded. Without
// a block around it, all of a message but its first line is indented, and what it says more
// than its head, so that nothing in its text can pass for a head. Claude Code marks each line as said by the hook, an empty
// one too, so none is put after a message's head or between two of them.
func (f forUser) atEnd() string {
	var parts []string
	for _, m := range f.Messages {
		head, text, has := strings.Cut(m, "\n\n")
		part := strings.ReplaceAll(head, "\n", "\n  ")
		if has {
			part += "\n    " + strings.ReplaceAll(text, "\n", "\n    ")
		}
		parts = append(parts, part)
	}
	parts = slices.DeleteFunc(append(parts, f.More, f.Text), func(s string) bool { return s == "" })
	return strings.Join(parts, "\n")
}

// fenceWord names whose the block is: the phone app shows it as the block's title.
const fenceWord = "nestbox"

// above is what stands above a text of Claude's: each message in a block of its own, in
// which nothing that somebody else wrote counts as Markdown.
func (f forUser) above() string {
	var out []string
	for _, m := range f.Messages {
		fence := strings.Repeat("`", max(3, longestRun(m, '`')+1))
		out = append(out, fence+fenceWord+"\n"+m+"\n"+fence)
	}
	if f.More != "" {
		out = append(out, f.More)
	}
	return strings.Join(out, "\n\n")
}

// longestRun is the length of the longest run of c in s.
func longestRun(s string, c rune) (most int) {
	n := 0
	for _, r := range s {
		if n++; r != c {
			n = 0
		}
		most = max(most, n)
	}
	return most
}

// showAround puts the messages that came in above a text of Claude's that is about to be
// shown, and what a notice tells below it.
// Claude Code shows the text when the program ends, so it takes no signal along, waits for
// nothing it does not need and, whatever fails, writes nothing: the text is then shown as
// it is. Of a text that comes in pieces, whose answers each take the place of their own
// piece, only the first and the last ask.
func showAround(ctx context.Context, o Options, in input, tr *logx.Trace) int {
	var piece struct {
		Text  json.RawMessage `json:"delta"`
		Index int             `json:"index"`
		Final bool            `json:"final"`
	}
	tr.Outcome, tr.Code = logx.Failed, cmp.Or(in.code, codeInputInvalid)
	var text []byte
	if json.Unmarshal(in.payload, &piece) == nil {
		text = bytes.TrimSpace(piece.Text)
	}
	if len(text) < 2 || text[0] != '"' {
		return 0
	}
	tr.Outcome, tr.Code = logx.Sent, ""
	which := map[bool]string{true: "first"}[piece.Index == 0]
	switch {
	case piece.Final && which != "":
		which = "only"
	case piece.Final:
		which = "last"
	case which == "":
		return 0
	}
	w := dialWarden(ctx, o.Layout)
	defer w.close()
	if w.conn == nil {
		tr.Outcome, tr.Code = logx.Failed, codeNoWarden
		return 0
	}
	shown := w.notice(ctx, displayEvent, tr.CID, which)
	if ctx.Err() != nil {
		tr.Outcome, tr.Code = logx.Failed, codeDeadline
		return 0
	}
	if shown.empty() {
		return 0
	}
	// The text goes back in the very characters of the input, which a reading and a
	// writing of it would not keep.
	var out bytes.Buffer
	out.WriteString(`{"hookSpecificOutput":{"hookEventName":"` + displayEvent + `","displayContent":"`)
	if above := shown.above(); above != "" {
		out.Write(inString(above + "\n\n"))
	}
	out.Write(text[1 : len(text)-1])
	if shown.Text != "" {
		out.Write(inString("\n\n" + shown.Text))
	}
	out.WriteString("\"}}\n")
	if _, err := o.Stdout.Write(out.Bytes()); err != nil {
		tr.Outcome, tr.Code = logx.Failed, codeReplyLost
		return 0
	}
	_, _ = w.call(ctx, OpDelivered, tr.CID, textArgs{Event: displayEvent, ID: tr.CID})
	return 0
}

// inString is s as it stands within the quotes of a JSON text.
func inString(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a text can always be written
	quoted := bytes.TrimSpace(b.Bytes())
	return quoted[1 : len(quoted)-1]
}
