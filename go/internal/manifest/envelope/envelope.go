// Package envelope is what crosses between nestbox and an extension: one JSON
// object each, an envelope, whatever carries it. The forms are declared here
// once: the reader holds an envelope to them, and the documents and the samples
// for the authors of extensions are made from them.
package envelope

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"time"
	"unicode/utf8"

	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

const (
	// ChannelLineMax is the most bytes of a line that an extension writes, without the
	// line break; the keeper passes on no longer one.
	ChannelLineMax = ipc.ExtLineMax
	// idMax is the most characters of an envelope's id.
	idMax = 64
)

// Envelope is one envelope: its type and id, and in Body the fields of its type,
// a pointer to the Form of the type's declaration. The number of the contract is
// not kept: an envelope is read and written for one.
type Envelope struct {
	Type string
	// ID is made by the side that sends first; an answer or an acknowledgement
	// has the one of what it answers. Only the answer to a line that was no
	// envelope has none.
	ID   string
	Body any
}

// InWords is what an envelope inside another is, in the documents.
func (Envelope) InWords() string { return "a whole envelope" }

// Error is why something is refused, as an answer gives it.
type Error struct {
	Code    string `json:"code" doc:"the code" need:"yes"`
	Message string `json:"message" doc:"what is wrong, for people; a program goes by the code" need:"yes"`
	Retry   bool   `json:"retry" doc:"whether the same request can succeed later" need:"yes"`
}

func (e *Error) Error() string { return e.Message }

// Refuse makes the error of a code.
func Refuse(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...), Retry: errorOf(code).Retry}
}

// Answer answers a request. Its fields beside error are those that the request's
// declaration names in Answer.
type Answer struct {
	// Error is nil when the request was done.
	Error *Error
	// Of are the answer's fields: when it is written, a pointer to the Answer of
	// the request's type, or nil; when it was read, an object of them as they
	// came, which To reads.
	Of any
}

// To reads the fields of an answer to a request of the type request.
func (a *Answer) To(request string) (any, error) {
	raw, _ := a.Of.(json.RawMessage)
	t := typeOf(request)
	if a.Error != nil || t.Answer == nil {
		return nil, nil
	}
	v := reflect.New(reflect.TypeOf(t.Answer))
	if err := decode(raw, v); err != nil {
		return nil, err
	}
	return v.Interface(), nil
}

// Write writes an envelope as one line.
func Write(w io.Writer, e Envelope) error {
	b, err := Encode(e)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// Encode is an envelope as its line has it, without the line break. It holds what
// it writes to the rules of the reader, but for the length: a line is limited
// where nestbox reads one. Bytes that are no text are written as U+FFFD.
func Encode(e Envelope) ([]byte, error) {
	head := struct {
		Protocol int    `json:"protocol"`
		Type     string `json:"type"`
		ID       string `json:"id,omitempty"`
	}{manifest.Interface, e.Type, e.ID}
	parts := []any{head}
	if a, ok := e.Body.(*Answer); ok && e.Type == typeAnswer {
		parts = append(parts, struct {
			Error *Error `json:"error"`
		}{a.Error}, a.Of)
	} else if form := typeOf(e.Type).Form; form == nil || reflect.TypeOf(e.Body) != reflect.PointerTo(reflect.TypeOf(form)) {
		return nil, fmt.Errorf("there is no envelope of the type %q with the fields of %T", e.Type, e.Body)
	} else {
		parts = append(parts, e.Body)
	}
	var out []byte
	for _, p := range parts {
		b, err := plain(p)
		if err != nil {
			return nil, fmt.Errorf("the envelope %s cannot be written: %w", e.Type, err)
		}
		if b = bytes.TrimSpace(b); bytes.Equal(b, []byte("null")) || bytes.Equal(b, []byte("{}")) {
			continue
		}
		if out == nil {
			out = b
			continue
		}
		out = append(append(out[:len(out)-1], ','), b[1:]...)
	}
	if _, refused := decodeAny(out); refused != nil {
		return nil, fmt.Errorf("the envelope %s cannot be written: %s", e.Type, refused.Message)
	}
	return out, nil
}

// plain is v as JSON whose <, > and & stand as they are.
func plain(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return b.Bytes(), err
}

// MarshalJSON and UnmarshalJSON are for an envelope inside another, such as the
// items of an answer.
func (e Envelope) MarshalJSON() ([]byte, error) { return Encode(e) }

func (e *Envelope) UnmarshalJSON(b []byte) error {
	got, refused := decodeAny(b)
	if refused != nil {
		return refused
	}
	*e = got
	return nil
}

// Decode reads one envelope: one whole JSON object in UTF-8 of at most ChannelLineMax
// bytes, no name twice in an object, of a type there is, with the fields its type
// needs, each of its form. A field that is not known is passed over, and null is a
// field left out but where its form says that null means something. With the error
// it gives what could be read of the type and the id, for the answer.
func Decode(line []byte) (Envelope, *Error) {
	if line = bytes.TrimSpace(line); len(line) > ChannelLineMax {
		return Envelope{}, Refuse(BadArguments, "the line is longer than %d bytes", ChannelLineMax)
	}
	return decodeAny(line)
}

// DecodeSaid is Decode for a line that an extension's program wrote on its channel.
func DecodeSaid(line []byte) (Envelope, *Error) {
	e, refused := Decode(line)
	if refused == nil && typeOf(e.Type).From == decl.ByNestbox {
		refused = Refuse(BadArguments, "an envelope of the type %s is nestbox's to write", e.Type)
	}
	return e, refused
}

// DecodeOwn is Decode for an envelope that nestbox wrote, which can be of any length.
func DecodeOwn(line []byte) (Envelope, *Error) { return decodeAny(bytes.TrimSpace(line)) }

// decodeAny is Decode for an envelope of any length.
func decodeAny(line []byte) (Envelope, *Error) {
	var e Envelope
	switch {
	case !utf8.Valid(line):
		return e, Refuse(BadArguments, "the line is not text in UTF-8")
	case len(line) == 0 || line[0] != '{':
		return e, Refuse(BadArguments, "the line is not one JSON object")
	}
	if err := whole(line); err != nil {
		e.ID = idIn(line)
		return e, Refuse(BadArguments, "the line is not one JSON object: %v", err)
	}
	var top map[string]json.RawMessage
	_ = json.Unmarshal(line, &top) // whole has read it
	var head struct {
		ID       string `json:"id"`
		Type     string `json:"type" need:"yes"`
		Protocol int    `json:"protocol" need:"yes"`
	}
	err := decode(line, reflect.ValueOf(&head))
	if n := utf8.RuneCountInString(head.ID); n <= idMax {
		e.ID = head.ID
	} else if err == nil {
		err = fmt.Errorf("id has %d characters, more than %d", n, idMax)
	}
	e.Type = head.Type
	switch t := typeOf(head.Type); {
	case err != nil:
		return e, Refuse(BadArguments, "%v", err)
	case head.Protocol != manifest.Interface:
		return e, Refuse(BadArguments, "protocol is %d, and this extension's is %d", head.Protocol, manifest.Interface)
	case t.Name == "":
		return e, Refuse(UnknownOperation, "there is no envelope of the type %s", quoted(head.Type))
	case e.ID == "" && t.Name != typeAnswer:
		return e, Refuse(BadArguments, "id is missing")
	case t.Name == typeAnswer:
		var a struct {
			Error *Error `json:"error" need:"yes"`
		}
		if err := decode(line, reflect.ValueOf(&a)); err != nil {
			return e, Refuse(BadArguments, "%v", err)
		}
		for _, own := range []string{"protocol", "type", "id", "error"} {
			delete(top, own)
		}
		rest, _ := plain(top)
		e.Body = &Answer{Error: a.Error, Of: json.RawMessage(rest)}
	default:
		body := reflect.New(reflect.TypeOf(t.Form))
		if err := decode(line, body); err != nil {
			return e, Refuse(BadArguments, "%v", err)
		}
		e.Body = body.Interface()
		if err := alone(e.Body, top); err != nil {
			return e, Refuse(BadArguments, "%v", err)
		}
	}
	return e, nil
}

// alone holds the fields of an envelope against each other.
func alone(body any, has map[string]json.RawMessage) error {
	switch b := body.(type) {
	case *Item:
		k := kindOf(b.Kind)
		if k.Name == "" {
			return nil // of a newer nestbox, for an extension that asked for it
		}
		for _, f := range k.Needs {
			if raw, ok := has[f]; !ok || isNull(raw) {
				return fmt.Errorf("%s is missing in an item of the kind %s", f, b.Kind)
			}
		}
	case *Poll:
		if b.Limit != nil && *b.Limit > manifest.WindowMax {
			return fmt.Errorf("limit is %d, more than %d", *b.Limit, manifest.WindowMax)
		}
		if b.Wait != nil && time.Duration(*b.Wait) > manifest.ItemTimeout {
			return fmt.Errorf("wait is longer than %s", textfmt.Span(manifest.ItemTimeout))
		}
	case *StatusOf:
		if (b.MessageID == "") == (b.SourceMsgID == "") {
			return errors.New("one of message_id and source_msg_id is needed")
		}
	case *InboxReply:
		if b.Text == "" {
			return errors.New("text is empty")
		}
	case *InboxReassign:
		if b.To == "" {
			return errors.New("to is empty")
		}
	case *Send:
		for _, f := range []string{"to", "reply_to", "source_msg_id", "from"} {
			if raw, ok := has[f]; ok && bytes.Equal(raw, []byte(`""`)) { // no slip becomes a message to nobody
				return fmt.Errorf("%s is empty", f)
			}
		}
		switch {
		case b.Text == "":
			return errors.New("text is empty")
		case b.To != "" && b.ReplyTo != "":
			return errors.New("to does not go with reply_to: the answer goes where that message came from")
		}
	}
	return nil
}

// Reader reads what an extension writes on a stream: envelopes, one to a line.
type Reader struct{ r *bufio.Reader }

// NewReader reads from r.
func NewReader(r io.Reader) *Reader { return &Reader{bufio.NewReader(r)} }

// Next reads the next line. A line that is no envelope is refused, and the one
// after it is read all the same; err is the stream's, io.EOF at its end. Empty
// lines are passed over, and the end of the stream in the middle of a line is a
// line refused.
func (r *Reader) Next() (e Envelope, refused *Error, err error) {
	for {
		line, long, err := r.line()
		blank := len(bytes.TrimSpace(line)) == 0 && !long
		switch {
		case err != nil && (blank || !errors.Is(err, io.EOF)):
			return Envelope{}, nil, err
		case blank:
		case err != nil:
			return Envelope{}, Refuse(BadArguments, "the last line has no end"), nil
		case long:
			return Envelope{}, Refuse(BadArguments, "the line is longer than %d bytes", ChannelLineMax), nil
		default:
			e, refused := DecodeSaid(line)
			return e, refused, nil
		}
	}
}

// line reads up to the next line break, keeping no more than a line may have.
func (r *Reader) line() (line []byte, long bool, err error) {
	for {
		part, err := r.r.ReadSlice('\n')
		if err == nil {
			part = part[:len(part)-1]
		}
		if len(line)+len(part) > ChannelLineMax+1 { // a carriage return may stand before the line break
			line, long = nil, true
		}
		if !long {
			line = append(line, part...)
		}
		if err == nil || !errors.Is(err, bufio.ErrBufferFull) {
			return line, long, err
		}
	}
}
