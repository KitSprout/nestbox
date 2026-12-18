package core

import "encoding/json"

// NotifyReadRefused is sent, with a ReadRefused, when the warden refuses a
// request for a read operation because its caller is not a terminal command
// with a real terminal, so the module that owns the kept content can record
// the attempt.
const NotifyReadRefused = "read_refused"

// ReadRefused is the data of NotifyReadRefused.
type ReadRefused struct {
	Op     string
	Caller Caller
	Args   json.RawMessage
}
