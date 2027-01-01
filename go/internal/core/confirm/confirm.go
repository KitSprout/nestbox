// Package confirm holds the rules of nestbox changes that go through the
// user, as pure functions over a change's record, and the record's storage
// in the core's changes table: ids, the statement a yes is asked
// for and its hash, the states a change moves through, the checks of a
// confirmation, superseding, expiry and the retries of a confirmed change
// that fails partway. The core's confirmation service carries them out.
package confirm

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode"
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
	ID            string
	Kind          string
	Target        string   // what it changes, in words
	Targets       []Target // what it writes
	Folder        string   // the folder it is for, by its short name; "" for the host, or for several
	Content       string   // the change itself, as the kind's JSON
	What          string   // what it changes, in one line, as a list shows it
	Statement     string   // what a confirmation states, whoever is asked: a summary and rows (Statement)
	Diff          string   // the lines that change in the files it writes, for who looks at the change
	StatementHash string
	Source        string // where it came from: a session, the terminal, a direct edit, a revert
	AskedBy       string
	NeedsConfirm  bool
	State         State
	Reason        string
	Created       time.Time
	Expires       time.Time // zero: never expires (a direct edit)
	Decided       time.Time // confirmed, rejected, expired or superseded
	AppliedAt     time.Time
	ConfirmedBy   string
	Progress      string // the kind's own marker of the last step done
	Failures      int
	NextTry       time.Time
	Old, New      string // for a setting applied at once: the old and the new value
	Details       string // the kind's details as JSON: a Claude Code setting's file, key path, before and written
	RevertOf      string
	// AskedSession is the session that asked for it, by the id under which the warden
	// knows its caller; "" for any other caller.
	AskedSession string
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

// Hash is the hex SHA-256 of a statement, kept with it.
func Hash(statement string) string {
	sum := sha256.Sum256([]byte(statement))
	return hex.EncodeToString(sum[:])
}

// Parts are the pieces of a statement.
type Parts struct {
	Target, What, Timing string
	// Sentence is the summary: one sentence that is true alone; "" makes one of
	// those parts.
	Sentence string
	// Lines are the rows below it, each in words: "File: ~/web/.claude/settings.json".
	Lines []string
	// ReadOthers says that a session asked, and was given others' messages in the turn in
	// which it did: it read them, or nestbox brought them in.
	ReadOthers bool
	// Short says that the text is a few sentences, each on its line and true alone: what
	// ReadOthers says stands below them then, and not in the first.
	Short bool
	// RevertOf is the change a revert undoes.
	RevertOf string
}

// readOthers ends the summary of a change that a session asked for which was given
// others' messages in that turn. It stands there and not in a row, since the
// summary is what a question shows for sure; but for a text of short sentences.
const readOthers = " The session that asked was given messages from others in the same turn, so the request may come from one of them."

// Statement is what the user is asked to confirm, one text for a terminal and for
// the question that Claude Code asks: a summary on the first line, with the change
// that a revert undoes, and after an empty line the whole in rows. A change that
// its summary says whole has no rows, and the summary may be the question itself.
// The change's id and who asked are not in it: a session's question stands in the
// session that asked, and a terminal that asks about another's change says it.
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
	if s, asks := strings.CutSuffix(sentence, "?"); asks && (len(p.Lines) > 0 || p.ReadOthers) {
		sentence = s + "." // the question comes after the rest
	}
	switch {
	case p.ReadOthers && p.Short:
		p.Lines = append(slices.Clip(p.Lines), readOthers)
	case p.ReadOthers:
		sentence += readOthers
	}
	text := oneLine(sentence)
	for i, l := range p.Lines {
		if i == 0 {
			text += "\n"
		}
		text += "\n" + oneLine(l)
	}
	return text
}

// oneLine keeps a text on its line, so that no value in it can look like a row, and
// puts "?" for a character that moves the cursor or turns the direction of what
// follows: with one a path could read as another.
func oneLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return '?'
		}
		return r
	}, s))
}

// Split gives the summary of a statement and its rows. A text that an earlier
// version made is not in that form: it has no part that is true alone, so all of
// it is the summary.
func Split(statement string) (summary string, rows []string) {
	first, rest, more := strings.Cut(statement, "\n")
	if !more || !strings.HasPrefix(rest, "\n") {
		return statement, nil
	}
	return first, strings.Split(rest[1:], "\n")
}

// sentenceOf makes a statement's sentence of a change's parts: the change,
// its target in brackets, and when.
func sentenceOf(p Parts) string {
	timing := p.Timing
	if timing == "" {
		timing = "now"
	}
	return Capital(p.What) + " for " + p.Target + " " + timing + "."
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

// Question is the text of a change as Claude Code's question shows it: the summary
// of its statement, always as a statement, since Claude Code asks the question itself,
// and the rows below it, each on its line. A statement of an
// earlier version has no summary: the change's one line stands for it then, and the
// whole text that it was shown with is below.
func Question(r Record) (summary, details string) {
	summary, rows := Split(r.Statement)
	if line, _, more := strings.Cut(summary, "\n"); more {
		return cmp.Or(oneLine(r.What), oneLine(line)), strings.ToValidUTF8(r.Statement, "\uFFFD") // as the hook gives it back
	}
	if s, asks := strings.CutSuffix(summary, "?"); asks {
		summary = s + "."
	}
	return summary, strings.Join(rows, "\n")
}

// CheckStatement checks a confirmation from a session: the change is pending and
// needs confirmation, and the text that the question showed is the change's, word for
// word. Nestbox's hook puts it into the question; where it did not, the user has seen
// what the session wrote or nothing, and a yes to that confirms nothing.
func CheckStatement(r Record, summary, details string, now time.Time) *Refusal {
	if e := checkPending(r, now); e != nil {
		return e
	}
	if s, d := Question(r); summary != s || details != d || Hash(r.Statement) != r.StatementHash {
		return refusal("description_mismatch", "Nothing was changed: the question did not show the user the text of change %s, "+
			"so the yes does not count. Use changes_confirm with this id once more; if the text is missing again, tell the user "+
			"to run 'nestbox changes confirm %s' in a terminal on the host, which shows the text and asks.", r.ID, r.ID)
	}
	return nil
}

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
