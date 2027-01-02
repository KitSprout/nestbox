package claudetext

import (
	"encoding/json"
	"strings"
)

// CopyKind is the kind of a record of a transcript copy.
type CopyKind int

// The records of a transcript copy that nestbox reads.
const (
	// CopyTurnStart: a user message.
	CopyTurnStart CopyKind = iota + 1
	// CopyInit: what Claude Code writes at the start of a turn, one that the session
	// begins by itself included, but also without a turn, as after a switch of the
	// permission mode in the app.
	CopyInit
	// CopyWork: Claude thinks or answers.
	CopyWork
	// CopyTurnEnd: every turn's end leaves one, an interrupted turn's included.
	CopyTurnEnd
	// CopyNewProcess: the record of the SessionStart hook, which each process
	// writes once.
	CopyNewProcess
	// CopyEndSession: the session was told to end.
	CopyEndSession
)

// CopyRecord is a record of the copy of a session's transcript that the service
// writes: one JSON record for each message it passes on.
type CopyRecord struct {
	Kind     CopyKind // 0 for a record of no known kind
	Resumed  bool     // of CopyNewProcess: the process goes on with an earlier session
	Archived bool     // of CopyEndSession: since the session is archived
}

// ParseCopyRecord reads a line of a transcript copy; ok is false when it is no
// record.
func ParseCopyRecord(line []byte) (rec CopyRecord, ok bool) {
	var r struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		Hook    string `json:"hook_name"`
		Request struct {
			Subtype string `json:"subtype"`
			Reason  string `json:"reason"`
		} `json:"request"`
	}
	if json.Unmarshal(line, &r) != nil {
		return CopyRecord{}, false
	}
	switch {
	case r.Type == "user":
		rec.Kind = CopyTurnStart
	case r.Type == "system" && r.Subtype == "init":
		rec.Kind = CopyInit
	case r.Type == "assistant", r.Type == "system" && r.Subtype == "thinking_tokens":
		rec.Kind = CopyWork
	case r.Type == "result":
		rec.Kind = CopyTurnEnd
	case r.Type == "system" && (r.Subtype == "hook_response" || r.Subtype == "hook_started") &&
		strings.HasPrefix(r.Hook, "SessionStart"):
		rec.Kind, rec.Resumed = CopyNewProcess, strings.HasSuffix(r.Hook, ":resume")
	case r.Type == "control_request" && r.Request.Subtype == "end_session":
		rec.Kind, rec.Archived = CopyEndSession, r.Request.Reason == "archived"
	}
	return rec, true
}

const (
	copyNameStart = "bridge-transcript-"
	copyNameEnd   = ".jsonl"
)

// CopyName is the file name of a session's transcript copy.
func CopyName(id string) string { return copyNameStart + id + copyNameEnd }

// CopySession is the session whose transcript copy has that file name; ok is
// false for another name.
func CopySession(name string) (id string, ok bool) {
	id, ok = strings.CutPrefix(name, copyNameStart)
	if !ok {
		return "", false
	}
	if id, ok = strings.CutSuffix(id, copyNameEnd); !ok || id == "" {
		return "", false
	}
	return id, true
}
