// Package api is the wire of the warden's local socket: one request and one
// response per message, each a 4-byte big-endian length followed by JSON. It
// holds the envelopes, the protocol versions the warden serves and the form
// of an error; the argument and reply types of each operation live with the
// module that declares it.
package api

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Version is the socket protocol version. A request of a higher version is
// answered with an error naming both.
const Version = 1

// PluginProtocol is the plugin protocol version the hook program and the tool
// process of this build speak. The warden also serves the protocols before it
// back to pluginProtocolsBack, so a service on an older plugin keeps working
// until its next idle restart. In 2 the tools and the operations have the names
// of their commands.
const PluginProtocol = 2

// pluginProtocolOldest is the oldest plugin protocol served, whatever
// pluginProtocolsBack allows: a tool process of 1 knows the tools by names that
// are gone.
const pluginProtocolOldest = 2

// pluginProtocolsBack is the number of older plugin protocols the warden
// serves beside the current one.
//
//nestbox:fixed plugin_protocols_back
const pluginProtocolsBack = 2

// MaxMessage bounds one message; a larger length is refused before
// allocating. The largest answers are whole records, such as every usage
// reading of the 90 days they are kept.
//
//nestbox:fixed message_max
const MaxMessage = 32 << 20

// Exit codes of the terminal commands. An error's Exit carries the one its
// command ends with.
const (
	ExitOK         = 0 // success; a query that could not read a value says why and succeeds
	ExitError      = 1 // error; a named item does not exist
	ExitUsage      = 2 // unknown option, bad value
	ExitNotAllowed = 3 // no real terminal, run under Claude Code, another user
	ExitWardenDown = 4 // the warden is not running
	ExitNoClaude   = 5 // no usable Claude Code
)

// Reason codes of errors the socket itself gives; modules add their own.
const (
	CodeVersion        = "request_version"
	CodePluginProtocol = "plugin_protocol"
	CodeNotAllowed     = "not_allowed"
	CodeUnknownOp      = "unknown_operation"
	CodeBadArgs        = "bad_arguments"
	CodeNotFound       = "not_found"
	CodeInternal       = "internal"
	CodeNewerData      = "database_newer"   // the answer to every request while the database is for a newer reader
	CodeTooLarge       = "answer_too_large" // the answer is over MaxMessage
	// CodeStarting: the warden cannot place the caller yet (it has just
	// started, or the caller's service has just been started); a hook spools its signal as when no warden answers, a tool call
	// can be made again in a moment.
	CodeStarting = "warden_starting"
)

// Request is one call. PV is set only by the hook program and the tool
// process. TTY says the caller's standard input and output are terminals; the
// warden still checks the caller's ancestry itself.
type Request struct {
	V    int             `json:"v"`
	Op   string          `json:"op"`
	CID  string          `json:"cid,omitempty"`
	PV   int             `json:"pv,omitempty"`
	TTY  bool            `json:"tty,omitempty"`
	Args json.RawMessage `json:"args,omitempty"`
	// Want asks for the answer in the public form of the operation's command;
	// nil gets the operation's reply as its module writes it.
	Want *Want `json:"want,omitempty"`
}

// Want is how much of a public form a request asks for.
type Want struct {
	Verbose bool `json:"verbose,omitempty"` // the fields of --verbose too
	Limit   int  `json:"limit,omitempty"`   // at most so many rows of a list; 0 for all
	// Fields are the names of --fields, by their paths; none for all of the level.
	Fields []string `json:"fields,omitempty"`
}

// NewRequest makes a request of op with correlation id cid; args, when not
// nil, is marshalled as the arguments.
func NewRequest(op, cid string, args any) (Request, error) {
	if op == "" {
		return Request{}, errors.New("request without an operation")
	}
	r := Request{V: Version, Op: op, CID: cid}
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return Request{}, err
		}
		r.Args = b
	}
	return r, nil
}

// NewPluginRequest is NewRequest for the hook program and the tool process:
// it carries this build's plugin protocol version.
func NewPluginRequest(op, cid string, args any) (Request, error) {
	r, err := NewRequest(op, cid, args)
	r.PV = PluginProtocol
	return r, err
}

// DecodeArgs unmarshals the arguments into v; no arguments leave v as it is.
func (r Request) DecodeArgs(v any) error {
	if len(r.Args) == 0 {
		return nil
	}
	return json.Unmarshal(r.Args, v)
}

// Error is the form of every refusal and failure: a stable reason code, a
// plain English sentence, where the call can be made instead when it was
// refused here, and the exit code a command ends with.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Where   string `json:"where,omitempty"`
	Exit    int    `json:"exit"`
	// Usage is a usage error's form of the command, the text of its Usage:
	// line; empty for another error.
	Usage string `json:"usage,omitempty"`
}

func (e *Error) Error() string {
	if e.Where == "" {
		return e.Message
	}
	return e.Message + " " + e.Where
}

// Response is the answer: Data when OK, else Error. Host is the name of the
// host that answers. Notices are conditions the user must know now, printed
// first, one line each.
type Response struct {
	V    int    `json:"v"`
	Host string `json:"host,omitempty"`
	// HostWas are the earlier names of the host, which recorded addresses can have: a
	// text shows none of them. A warden of before leaves them out.
	HostWas []string        `json:"host_was,omitempty"`
	OK      bool            `json:"ok"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   *Error          `json:"error,omitempty"`
	Notices []string        `json:"notices,omitempty"`
	// Public says that Data is the public form that the request asked for; a
	// warden that does not know such a request leaves it out.
	Public bool `json:"public,omitempty"`
	// WaitingFor names a job that may not be cut short, in the answer to a
	// request that is to be sent again when the job has ended.
	WaitingFor string `json:"waiting_for,omitempty"`
	// Reply is the module's own reply that the text in Data was laid out from,
	// for the process that made it: it does not go over the socket.
	Reply any `json:"-"`
}

// Reply is a successful response carrying data.
func Reply(data any) (Response, error) {
	r := Response{V: Version, OK: true}
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return Response{}, err
		}
		r.Data = b
	}
	return r, nil
}

// Fail is a response carrying an error.
func Fail(e *Error) Response { return Response{V: Version, Error: e} }

// DecodeData unmarshals the data into v, or returns the response's error.
func (r Response) DecodeData(v any) error {
	if !r.OK {
		if r.Error != nil {
			return r.Error
		}
		return errors.New("nestbox answered with an error and no reason")
	}
	if len(r.Data) == 0 {
		return nil
	}
	return json.Unmarshal(r.Data, v)
}

// CheckVersion refuses a request whose socket protocol this warden does not
// speak.
func CheckVersion(v int) *Error {
	switch {
	case v < 1:
		return &Error{Code: CodeVersion, Message: "The request has no protocol version.", Exit: ExitError}
	case v > Version:
		return &Error{Code: CodeVersion, Exit: ExitError, Message: fmt.Sprintf(
			"The request's protocol version %d is newer than the running nestbox's %d; update nestbox.", v, Version)}
	}
	return nil
}

// CheckPluginAgainst refuses a plugin request whose protocol a warden whose
// current plugin protocol is current does not serve.
func CheckPluginAgainst(current, pv int) *Error {
	switch {
	case pv < 1:
		return &Error{Code: CodePluginProtocol, Message: "The plugin request has no protocol version.", Exit: ExitError}
	case pv > current:
		return &Error{Code: CodePluginProtocol, Exit: ExitError, Message: fmt.Sprintf(
			"The plugin's protocol %d is newer than the running nestbox's %d.", pv, current)}
	case pv < max(current-pluginProtocolsBack, pluginProtocolOldest):
		return &Error{Code: CodePluginProtocol, Exit: ExitError, Message: fmt.Sprintf(
			"The plugin's protocol %d is no longer served; signals and tools pause until the session starts again (a service's session at the service's next restart).", pv)}
	}
	return nil
}

// ErrTooLarge is the error of a message over MaxMessage; nothing of it was
// written.
var ErrTooLarge = errors.New("message too large")

// WriteMessage marshals v and writes it as one message.
func WriteMessage(w io.Writer, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(body) > MaxMessage {
		return fmt.Errorf("%w: %d bytes", ErrTooLarge, len(body))
	}
	buf := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(buf[:4], uint32(len(body)))
	copy(buf[4:], body)
	_, err = w.Write(buf)
	return err
}

// ReadMessage reads one message into v.
func ReadMessage(r io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > MaxMessage {
		return fmt.Errorf("%w: %d bytes", ErrTooLarge, n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return fmt.Errorf("truncated message: %w", err)
	}
	return json.Unmarshal(body, v)
}

// ErrNotSent wraps a call's error when the request did not reach the warden
// whole, so nothing of it was done and it may be sent again on a new
// connection. Any other error of a call leaves its outcome unknown.
var ErrNotSent = errors.New("the request was not sent")

// Call sends one request on conn and reads its response.
func Call(conn io.ReadWriter, req Request) (Response, error) {
	if err := WriteMessage(conn, req); err != nil {
		return Response{}, fmt.Errorf("%w: %v", ErrNotSent, err)
	}
	var resp Response
	if err := ReadMessage(conn, &resp); err != nil {
		return Response{}, fmt.Errorf("reading the reply: %w", err)
	}
	return resp, nil
}
