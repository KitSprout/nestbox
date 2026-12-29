package extension

// The command line prepares a change of an extension, places its code and moves its
// data; what is kept of the extension it asks the warden for and has it written.
const (
	OpRow   = "extension_row"
	OpWrite = "extension_write"
)

// RowArgs name the extension.
type RowArgs struct {
	Extension string `json:"extension" doc:"the installed extension's name"`
}

// RowReply is what is kept of it.
type RowReply struct {
	Row
	// ReportReason is why its last report was not taken; "" when it was.
	ReportReason string `json:"report_reason,omitempty"`
}

// WriteArgs are a record to be written.
type WriteArgs struct {
	Extension string `json:"extension" doc:"the extension's name"`
	From      int64  `json:"from" doc:"the revision of the row that the record was made from; 0 for an extension that is added"`
	// Record holds no secret setting: those are in files of their own.
	Record *Record `json:"record" doc:"what is chosen and which version runs; null takes the extension away"`
}

// CodeChanged is the code of a write whose row is another by now.
const CodeChanged = "extension_changed"
