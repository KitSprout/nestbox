// Package confirm holds the rules of nestbox changes that go through the
// user, as pure functions over a change's record, and the record's storage
// in the core's changes table: ids, the description and its hash, the
// statement a terminal asks about, the states a change moves through, the checks of a
// confirmation, superseding, expiry and the retries of a confirmed change
// that fails partway. The core's confirmation service carries them out.
package confirm

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
)

const (
	// changeIDChars is the number of characters after "chg-" in a change
	// id.
	//
	//nestbox:fixed change_id_chars
	changeIDChars = 4
	// applyStallCount: the failed apply that opens the stalled-apply event.
	//
	//nestbox:fixed apply_stall_count
	applyStallCount = 3
)

// applyRetryBackoff are the waits before retrying a confirmed change that
// failed partway, from the failed step, and a step of a service's start that
// failed; past the list the last one repeats.
//
//nestbox:fixed apply_retry_backoff
var applyRetryBackoff = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute,
	5 * time.Minute}

// idAlphabet leaves out characters people confuse (0 and O, 1, I and L, 5 and
// S, 2 and Z, 8 and B), so a short change id is easy to read and type.
const idAlphabet = "ACDEFGHJKMNPQRTUVWXY34679"

// State is a change's state.
type State string

const (
	Pending    State = "pending"    // waiting for confirmation, until it expires
	Applying   State = "applying"   // confirmed (or needing none) and being applied
	Applied    State = "applied"    // in force
	Failed     State = "failed"     // refused while applying, for its content; nothing is retried
	Rejected   State = "rejected"   // rejected or withdrawn
	Expired    State = "expired"    // not confirmed in time
	Superseded State = "superseded" // a newer pending change for the same target replaced it
)

// Ended reports whether the state is final.
func (s State) Ended() bool { return s != Pending && s != Applying }

// Record is one change as the changes table keeps it.
type Record struct {
	ID              string
	Kind            string
	Target          string // what it changes, in words
	Lock            string // what it writes: changes of the same lock supersede and wait for each other
	Content         string // the change itself, as the kind's JSON
	Description     string // what a session's confirmation states, in full
	Statement       string // what a terminal asks about, short
	DescriptionHash string
	Source          string // where it came from: a session, the terminal, a direct edit, a revert
	AskedBy         string
	NeedsConfirm    bool
	State           State
	Reason          string
	Created         time.Time
	Expires         time.Time // zero: never expires (a direct edit)
	Decided         time.Time // confirmed, rejected, expired or superseded
	AppliedAt       time.Time
	ConfirmedBy     string
	Progress        string // the kind's own marker of the last step done
	Failures        int
	NextTry         time.Time
	Old, New        string // for a setting applied at once: the old and the new value
	Details         string // the kind's details as JSON: a Claude Code setting's file, key path, before and written
	RevertOf        string
}

// draw returns n characters drawn from the id alphabet.
func draw(n int) string {
	b := make([]byte, n)
	max := big.NewInt(int64(len(idAlphabet)))
	for i := range b {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic("crypto/rand: " + err.Error())
		}
		b[i] = idAlphabet[k.Int64()]
	}
	return string(b)
}

// NewID returns a change id that taken does not know, such as chg-7K3M.
func NewID(taken func(string) bool) string {
	for {
		id := "chg-" + draw(changeIDChars)
		if !taken(id) {
			return id
		}
	}
}

// Hash is the hex SHA-256 of a description, kept with it.
func Hash(description string) string {
	sum := sha256.Sum256([]byte(description))
	return hex.EncodeToString(sum[:])
}

// Describe writes the description of a change: its id, target, change,
// source, when it takes effect, what else it affects, and whether the
// proposing session read other sessions' messages in its current
// turn.
func Describe(id string, p Parts) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Change %s\n", id)
	fmt.Fprintf(&b, "Target: %s\n", p.Target)
	fmt.Fprintf(&b, "Change: %s\n", p.Change)
	fmt.Fprintf(&b, "Source: %s\n", p.Source)
	fmt.Fprintf(&b, "Takes effect: %s\n", p.Timing)
	if len(p.Affected) > 0 {
		fmt.Fprintf(&b, "Also affects: %s\n", strings.Join(p.Affected, "; "))
	}
	for _, n := range p.Notes {
		fmt.Fprintf(&b, "%s\n", n)
	}
	switch {
	case p.FromSession && p.ReadOthers:
		b.WriteString("Read other sessions' messages in the turn that asked: yes\n")
	case p.FromSession:
		b.WriteString("Read other sessions' messages in the turn that asked: no\n")
	}
	return b.String()
}

// What is the first line of a description's Change: what the change does,
// in one line; "" when the description has none.
func What(description string) string {
	for _, l := range strings.Split(description, "\n") {
		if s, ok := strings.CutPrefix(l, "Change: "); ok {
			// A Claude Code setting's change goes on with its changed
			// lines after a colon; the line alone ends before it.
			return strings.TrimSuffix(strings.TrimSpace(s), ":")
		}
	}
	return ""
}

// Parts are the pieces of a description and of a statement.
type Parts struct {
	Target, Change, Source, Timing string
	Affected, Notes                []string
	FromSession                    bool // proposed by a session, so the read mark is stated
	ReadOthers                     bool
	// Sentence is the kind's statement for a terminal: target, change and
	// when in one sentence; "" makes one of those parts.
	Sentence string
	// Lines are what a terminal also states before the question (how far
	// an add's trust reaches, a Claude Code setting's changed lines).
	Lines []string
	// Terminal says the source is the terminal that is asked: the statement
	// leaves it out.
	Terminal bool
	// RevertOf is the change a revert undoes.
	RevertOf string
}

// Statement is what a terminal asks the user to confirm, short: the kind's
// sentence naming the target, the change and when (one made of those parts
// when the kind gives none) with the change a revert undoes, the kind's
// lines, and, when the proposing session read other sessions' messages in
// the turn that asked, that it did. Who asked and when is said by the
// command that asks; the change id is not in it.
func Statement(p Parts) string {
	sentence := p.Sentence
	if sentence == "" {
		sentence = sentenceOf(p)
	}
	if p.RevertOf != "" {
		// The change it undoes goes into the sentence: "..., undoing
		// chg-7K3M?" or "..., undoing chg-7K3M."
		if end := sentence[len(sentence)-1:]; end == "?" || end == "." {
			sentence = sentence[:len(sentence)-1] + ", undoing " + p.RevertOf + end
		} else {
			sentence += ", undoing " + p.RevertOf
		}
	}
	lines := append([]string{sentence}, p.Lines...)
	if p.FromSession && p.ReadOthers {
		lines = append(lines, "In the turn that asked, it read other sessions' messages.")
	}
	return strings.Join(lines, "\n")
}

// sentenceOf makes a statement's sentence of a change's parts: the change,
// its target in brackets, and when.
func sentenceOf(p Parts) string {
	timing := p.Timing
	if timing == "" {
		timing = "now"
	}
	return Capital(p.Change) + " for " + p.Target + " " + timing + "."
}

// Capital writes s with its first letter in capitals.
func Capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// Refusal is why a confirmation, rejection or display is refused; Code is
// a stable reason code.
type Refusal struct {
	Code, Message string
}

func (r *Refusal) Error() string { return r.Message }

func refusal(code, format string, a ...any) *Refusal {
	return &Refusal{Code: code, Message: fmt.Sprintf(format, a...)}
}

// Pendingness refuses a change that is not pending, saying what it is.
func notPending(r Record) *Refusal {
	switch r.State {
	case Expired:
		return refusal("change_expired", "Change %s expired without being confirmed.", r.ID)
	case Superseded:
		return refusal("change_superseded", "Change %s was replaced: %s", r.ID, r.Reason)
	}
	return refusal("change_not_pending", "Change %s is not pending; it is %s.", r.ID, r.State)
}

// CheckDescription checks a confirmation from a session: the change is
// pending and needs confirmation, and the description given is the one it
// was proposed with, word for word: how it is spaced and broken into lines is
// not compared, since a text that is shown and typed again does not keep it.
func CheckDescription(r Record, description string, now time.Time) *Refusal {
	if e := checkPending(r, now); e != nil {
		return e
	}
	if !sameWords(description, r.Description) || Hash(r.Description) != r.DescriptionHash {
		return refusal("description_mismatch", "The description does not match change %s; show it again "+
			"and confirm what it says.", r.ID)
	}
	return nil
}

func sameWords(a, b string) bool { return slices.Equal(strings.Fields(a), strings.Fields(b)) }

func checkPending(r Record, now time.Time) *Refusal {
	if r.State != Pending {
		return notPending(r)
	}
	if !r.Expires.IsZero() && !now.Before(r.Expires) {
		return refusal("change_expired", "Change %s expired without being confirmed.", r.ID)
	}
	if !r.NeedsConfirm {
		return refusal("no_confirmation_needed", "Change %s needs no confirmation.", r.ID)
	}
	return nil
}

// CheckTerminal checks a confirmation answered yes at a real terminal: the
// change is pending and needs confirmation.
func CheckTerminal(r Record, now time.Time) *Refusal { return checkPending(r, now) }

// Superseded lists the pending changes that a new pending change of lock
// replaces: every other pending change of the same lock.
func SupersededBy(pending []Record, lock, id string) []Record {
	var out []Record
	for _, r := range pending {
		if r.State == Pending && r.Lock == lock && r.ID != id {
			out = append(out, r)
		}
	}
	return out
}

// RetryAfter is the wait before the next try of a change, or of a step of a
// service's start, that has failed failures times.
func RetryAfter(failures int) time.Duration {
	if failures < 1 {
		return 0
	}
	if failures > len(applyRetryBackoff) {
		return applyRetryBackoff[len(applyRetryBackoff)-1]
	}
	return applyRetryBackoff[failures-1]
}

// Stalls reports whether this failure is the one that opens the
// stalled-apply event.
func Stalls(failures int) bool { return failures == applyStallCount }

// Stalled reports whether a change with this many failed applies has opened
// the stalled-apply event, which its end then closes.
func Stalled(failures int) bool { return failures >= applyStallCount }
