package claudetext

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"nestbox/internal/pattern"
)

// The file in which a service keeps the computer that its folder is in the app, and which
// session it takes up first when it starts. It is not documented: what was seen holds
// "environmentId", the computer, and "sessionId", a session's id at the backend or "".

// HostPointer is the name of the file of a service that starts with no session. A program
// file that holds it knows both.
const HostPointer = "bridge-pointer.host.json"

const (
	pointerSession  = "sessionId"
	pointerComputer = "environmentId"
)

var (
	sessionAtBackend  = pattern.Late(`^(cse|session)_[0-9A-Za-z_]+$`)
	computerAtBackend = pattern.Late(`^env_[0-9A-Za-z_]+$`)
)

// atBackend is what a session's id has in both of its forms.
func atBackend(id string) string {
	_, rest, _ := strings.Cut(id, "_")
	return rest
}

// ErrPointer is the error of a file that does not have the form that was seen.
var ErrPointer = errors.New("Claude Code's record of the service does not have the known form")

// NameFirst is the content of such a file with the session named as the one that the
// service takes up first. All else stays as it is, to the byte. It is refused where the
// form is not the known one. A session's id has two forms, cse_ and session_ before the
// same: the file holds the second, from which Claude Code makes the first by itself.
func NameFirst(content []byte, session string) ([]byte, error) {
	if !sessionAtBackend().MatchString(session) || !json.Valid(content) {
		return nil, ErrPointer
	}
	d := json.NewDecoder(bytes.NewReader(content))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, ErrPointer
	}
	seen := map[string]bool{}
	from, to := 0, 0
	for d.More() {
		t, err := d.Token()
		key, _ := t.(string)
		if err != nil || seen[key] {
			return nil, ErrPointer // one key twice: which of them counts is not known
		}
		seen[key] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return nil, ErrPointer
		}
		var value string
		switch text := json.Unmarshal(raw, &value) == nil && raw[0] == '"'; key {
		case pointerSession:
			if !text || value != "" && !sessionAtBackend().MatchString(value) {
				return nil, ErrPointer
			}
			to = int(d.InputOffset())
			from = to - len(raw)
		case pointerComputer:
			if !text || !computerAtBackend().MatchString(value) {
				return nil, ErrPointer
			}
		}
	}
	if _, err := d.Token(); err != nil || !seen[pointerSession] || !seen[pointerComputer] {
		return nil, ErrPointer
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrPointer
	}
	name, _ := json.Marshal("session_" + atBackend(session))
	return bytes.Join([][]byte{content[:from], name, content[to:]}, nil), nil
}
