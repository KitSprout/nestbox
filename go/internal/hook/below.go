package hook

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"

	"nestbox/internal/logx"
)

// notice asks for what the user is shown at the event; any failure gives nothing.
func (w *warden) notice(ctx context.Context, event, cid string) string {
	var t struct{ Text string }
	resp, code := w.call(ctx, OpNotice, cid, textArgs{Event: event, ID: cid})
	if code != "" || resp.DecodeData(&t) != nil {
		return ""
	}
	return t.Text
}

// showBelow puts what a notice tells below a text of Claude's that is about to be shown.
// Claude Code shows the text when the program ends, so it takes no signal along, waits for
// nothing it does not need and, whatever fails, writes nothing: the text is then shown as
// it is. Of a text that comes in pieces, whose answers each take the place of their own
// piece, only the last asks.
func showBelow(ctx context.Context, o Options, in input, tr *logx.Trace) int {
	var piece struct {
		Text  json.RawMessage `json:"delta"`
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
	if !piece.Final {
		return 0
	}
	w := dialWarden(ctx, o.Layout)
	defer w.close()
	if w.conn == nil {
		tr.Outcome, tr.Code = logx.Failed, codeNoWarden
		return 0
	}
	below := w.notice(ctx, displayEvent, tr.CID)
	if ctx.Err() != nil {
		tr.Outcome, tr.Code = logx.Failed, codeDeadline
		return 0
	}
	if below == "" {
		return 0
	}
	// The text goes back in the very characters of the input, which a reading and a
	// writing of it would not keep.
	var out bytes.Buffer
	out.WriteString(`{"hookSpecificOutput":{"hookEventName":"` + displayEvent + `","displayContent":`)
	out.Write(text[:len(text)-1])
	var added bytes.Buffer
	enc := json.NewEncoder(&added)
	enc.SetEscapeHTML(false)
	if enc.Encode("\n\n"+below) != nil {
		return 0
	}
	out.Write(bytes.TrimSpace(added.Bytes())[1:])
	out.WriteString("}}\n")
	if _, err := o.Stdout.Write(out.Bytes()); err != nil {
		tr.Outcome, tr.Code = logx.Failed, codeReplyLost
		return 0
	}
	_, _ = w.call(ctx, OpDelivered, tr.CID, textArgs{Event: displayEvent, ID: tr.CID})
	return 0
}
