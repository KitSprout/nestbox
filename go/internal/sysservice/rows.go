package sysservice

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"nestbox/internal/pattern"
)

// The names of the rows install records for the start-at-boot check, in the
// setup_steps table (a name, a text value). The warden reads the same rows to
// check and put back the files, so the forms live here, beside the check.
const (
	// BootFilePrefix starts the row that holds the SHA-256 of a start-at-boot
	// file as install wrote it: the name is the prefix and the file's path,
	// the value the digest in hex (Hash).
	BootFilePrefix = "bootfile:"
	// SpecRow is the row that holds the Spec install made the definitions
	// from (EncodeSpec), so a put-back writes the same content.
	SpecRow = "service:spec"
	// ClaudeRow holds the Claude Code version install verified, as JSON
	// with its "version" and "exe"; until the module that manages Claude
	// Code versions exists it is the one version the services run.
	ClaudeRow = "claude:info"
	// SetupCompleteRow is written once install saw the host entry
	// online.
	SetupCompleteRow = "setup_complete"
)

// BootFileRow is the name of the row of the start-at-boot file at path.
func BootFileRow(path string) string { return BootFilePrefix + path }

// BootFilePath is the path a boot file row's name stands for; ok is false for
// the name of any other row.
func BootFilePath(row string) (path string, ok bool) { return strings.CutPrefix(row, BootFilePrefix) }

// EncodeSpec is the value of the Spec row: one line of JSON.
func EncodeSpec(spec Spec) (string, error) {
	b, err := json.Marshal(spec)
	return string(b), err
}

// DecodeSpec reads the value of the Spec row.
func DecodeSpec(text string) (Spec, error) {
	var spec Spec
	err := json.Unmarshal([]byte(text), &spec)
	return spec, err
}

// KnownSpec says whether text is a value of the Spec row that a version up to this one
// writes. Another is of a later nestbox, which runs in a way of its own; found names
// it then, by the word it has for the way, else by what this version does not know of
// it. Nothing else of the record is shown, since its environment can hold a secret.
func KnownSpec(text string) (found string, known bool) {
	const unread = "its parts cannot be read"
	var doc map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &doc) != nil {
		return unread, false
	}
	var way string
	if json.Unmarshal(doc["run"], &way) == nil && wayWord().MatchString(way) {
		return strconv.Quote(way), false
	}
	for _, name := range slices.Sorted(maps.Keys(doc)) {
		if name != "exe" && name != "env" && name != "user" {
			if !wayWord().MatchString(name) {
				return unread, false
			}
			return strconv.Quote(name), false
		}
	}
	switch spec, err := DecodeSpec(text); {
	case err != nil:
		return unread, false
	case spec.Exe == "":
		return "it names no program", false
	}
	return "", true
}

// wayWord is a word as a record of nestbox's names a thing by.
var wayWord = pattern.Late(`^[a-z][a-z0-9_-]{0,31}$`)
