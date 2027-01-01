package claudetext

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"nestbox/internal/pattern"
)

// Status line kinds.
const (
	KindConnected    = "connected"
	KindReconnecting = "reconnecting"
	KindGaveUp       = "gave_up"
	KindUnknown      = "unknown"
)

// StatusLine is the newest status the service printed.
type StatusLine struct {
	Kind string // KindConnected, KindReconnecting, KindGaveUp or KindUnknown
	Text string // the line without control codes and spinner, e.g. "Connected · studio/notes"
}

// StripANSI removes terminal control sequences (CSI, OSC and the other escape
// forms) and control characters from a service's output, keeping newlines and
// tabs. A carriage return becomes a newline, so a line redrawn in place reads
// as a new line. A sequence cut off at either end of the buffer (the keeper's
// ring buffer wraps) is dropped.
func StripANSI(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		c := b[i]
		switch {
		case c == 0x1b:
			i = skipEscape(b, i)
		case c == '\r':
			if i+1 < len(b) && b[i+1] == '\n' {
				i++
				continue
			}
			out = append(out, '\n')
			i++
		case c == '\n' || c == '\t':
			out = append(out, c)
			i++
		case c < 0x20 || c == 0x7f:
			i++
		default:
			out = append(out, c)
			i++
		}
	}
	return out
}

// skipEscape returns the index just after the escape sequence starting at
// b[i] (which is ESC), or len(b) when the sequence is incomplete.
func skipEscape(b []byte, i int) int {
	if i+1 >= len(b) {
		return len(b)
	}
	c := b[i+1]
	switch {
	case c == '[': // CSI: parameter and intermediate bytes, then a final byte
		j := i + 2
		for j < len(b) && b[j] >= 0x20 && b[j] <= 0x3f {
			j++
		}
		if j >= len(b) {
			return len(b)
		}
		if b[j] >= 0x40 && b[j] <= 0x7e {
			return j + 1
		}
		return j
	case c == ']' || c == 'P' || c == 'X' || c == '^' || c == '_': // OSC, DCS, SOS, PM, APC
		for j := i + 2; j < len(b); j++ {
			if b[j] == 0x07 {
				return j + 1
			}
			if b[j] == 0x1b {
				if j+1 >= len(b) {
					return len(b)
				}
				if b[j+1] == '\\' {
					return j + 2
				}
			}
		}
		return len(b)
	case c >= 0x20 && c <= 0x2f: // nF: intermediates, then a final byte
		j := i + 1
		for j < len(b) && b[j] >= 0x20 && b[j] <= 0x2f {
			j++
		}
		if j >= len(b) {
			return len(b)
		}
		return j + 1
	case c >= 0x30 && c <= 0x7e: // two-byte forms (ESC 7, ESC M, ...)
		return i + 2
	default:
		return i + 1
	}
}

// spinner is the decoration before the status words: "·✔︎· ", "·|· ", "·—· ".
var spinner = pattern.Late(`^·[^·\s]{1,3}·\s*`)

// What tells a status line, and which. "Reconnected" is what Claude Code
// 2.1.328 prints when it reconnects by itself, "[14:41:43] Reconnected after
// 1s"; it does not draw the Connected line again (seen 2026-11-19), so it ends
// a Reconnecting line as a Connected one would. "Ready" is a registered service
// without a pre-created session (11-18). The second give-up drops the
// environment ("[12:28:15] Error: Persistent errors for 10 minutes, giving
// up.", 2.1.345, 2026-12-18).
const (
	statusConnected    = "Connected · "
	statusReady        = "Ready · "
	statusReconnecting = "Reconnecting · retrying in"
	statusReconnected  = "] Reconnected after "
	statusUnreachable  = "Error: Server unreachable for"
	statusPersistent   = "Error: Persistent errors for"
)

// classify reports the kind of one output line, or "" when it is not a
// status line.
func classify(line string) (kind, text string) {
	l := strings.TrimSpace(line)
	switch {
	case strings.Contains(l, statusUnreachable), strings.Contains(l, statusPersistent):
		kind = KindGaveUp
	case strings.Contains(l, statusReconnecting):
		kind = KindReconnecting
	case reconnected(l), hasWord(l, statusConnected), hasWord(l, statusReady):
		kind = KindConnected
	default:
		return "", ""
	}
	return kind, spinner().ReplaceAllString(l, "")
}

// reconnected tells the line of a connection that is there again.
func reconnected(l string) bool { return strings.Contains(l, statusReconnected) }

// hasWord reports whether w occurs in l not preceded by a letter.
func hasWord(l, w string) bool {
	for off := 0; off < len(l); {
		i := strings.Index(l[off:], w)
		if i < 0 {
			return false
		}
		i += off
		if i == 0 {
			return true
		}
		if r, _ := utf8.DecodeLastRuneInString(l[:i]); !unicode.IsLetter(r) {
			return true
		}
		off = i + len(w)
	}
	return false
}

// LastStatusLine reads the service's status from its stdout. The service
// redraws a block of lines (the status line, then capacity, the claude.ai
// address, "space to show QR code", finished sessions), so "the last
// line" is the last line that is a status line. It reports false when
// no status line was printed yet.
func LastStatusLine(stdout []byte) (StatusLine, bool) {
	lines := strings.Split(string(StripANSI(stdout)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if kind, text := classify(lines[i]); kind != "" {
			return StatusLine{Kind: kind, Text: text}, true
		}
	}
	return StatusLine{Kind: KindUnknown}, false
}

// StatusLines lists every status line of a service's output, oldest first
// (the format check reads a test service going through registered,
// Reconnecting and back).
func StatusLines(out []byte) []StatusLine {
	var lines []StatusLine
	for _, l := range strings.Split(string(StripANSI(out)), "\n") {
		if kind, text := classify(l); kind != "" {
			lines = append(lines, StatusLine{Kind: kind, Text: text})
		}
	}
	return lines
}

// Reasons a person must handle. The warden shows them as the needs_action
// reason; trust and consent are first rewritten once.
const (
	NeedTrust    = "trust_refused"           // the pre-written trust key was not accepted
	NeedConsent  = "consent_refused"         // detected only: reported as trust_refused after the one rewrite (status has one code)
	NeedQuestion = "question_unanswered"     // another first-run question went unanswered (detected and logged, not held)
	NeedDisabled = "remote_control_disabled" // Remote Control is off for the account or organization
	NeedEnv      = "remote_control_env"      // an environment variable or setting makes it unusable
	NeedLogin    = "login_invalid"           // the sign-in cannot be used for Remote Control
	// NeedAccount is not a person's job here: the module of the login reads
	// the login and records the change; the keeper's restarts bring the
	// service back on the new account.
	NeedAccount = "account_changed"
	// NeedLoginPolicy is a refusal of the sign-in that `claude auth status`
	// cannot see (trusted devices, the organization's eligibility): the
	// login reads valid, so only the service's own words tell. Held as
	// login_invalid, a person's job, with a trial start now and then.
	NeedLoginPolicy = "login_policy"
)

// phraseUntrusted is how Claude Code says that the trust in a folder was not
// accepted; running claude there once asks for it.
const phraseUntrusted = "Workspace not trusted"

// SaysUntrusted tells whether the text of an error says so.
func SaysUntrusted(text string) bool { return strings.Contains(text, phraseUntrusted) }

// The other phrases that name a cause only a person can clear, exactly as Claude
// Code prints them.
const (
	phraseConsentUnanswered = `"Enable Remote Control?" got no answer`
	phraseConsentAsked      = "Enable Remote Control? (y/n)"
	phraseQuestion          = `Remote Control did not start: "`
	phrasePolicyDisabled    = "Remote Control is disabled by your organization's policy"
	phrasePolicyOff         = "Remote Control was turned off by your organization's policy"
	phraseNoOrganization    = "Remote Control isn't available for your organization"
	phraseNotEnabled        = "Remote Control isn't enabled for this account"
	phraseNotYet            = "Remote Control is not yet enabled for your account"
	phraseFeatureFlags      = "Remote Control requires feature-flag evaluation"
	phraseOtherHost         = "Remote Control is only available when using Claude via api.anthropic.com"
	phraseNoSubscription    = "Remote Control requires claude.ai subscription auth"
	phraseLoggedOut         = "You must be logged in to use Remote Control"
	phraseNarrowLogin       = "Remote Control requires a full-scope login token"
	phraseEligibility       = "Unable to determine your organization for Remote Control eligibility"
	phraseTrustedDevice     = "requires Trusted Devices for Remote Control"
	phraseDeviceSession     = "session expired for trusted-device check"
	phraseAccountChanged    = "signed-in claude.ai account or organization changed on this machine"
)

// reasonPhrases are the texts `claude remote-control` prints for each reason,
// from the official remote-control and errors pages (troubleshooting
// entries, saved 2026-11-16) and a test with a real one. The first match on a line
// wins. Network-shaped texts ("Couldn't verify ...", "Remote credentials
// fetch failed") are deliberately absent: they are retried, not a person's job.
// The phrases are Claude Code's words, kept exactly as it prints them: where
// it says machine or server, nestbox's own words (host, service) do not apply.
var reasonPhrases = []struct{ phrase, reason string }{
	{phraseUntrusted, NeedTrust},
	{phraseConsentUnanswered, NeedConsent},
	{phraseConsentAsked, NeedConsent},
	{phraseQuestion, NeedQuestion},
	{phrasePolicyDisabled, NeedDisabled},
	{phrasePolicyOff, NeedDisabled},
	{phraseNoOrganization, NeedDisabled},
	{phraseNotEnabled, NeedDisabled},
	{phraseNotYet, NeedDisabled},
	{phraseFeatureFlags, NeedEnv},
	{phraseOtherHost, NeedEnv},
	{phraseNoSubscription, NeedEnv},
	{phraseLoggedOut, NeedLogin},
	{phraseNarrowLogin, NeedLogin},
	{phraseEligibility, NeedLoginPolicy},
	{phraseTrustedDevice, NeedLoginPolicy},
	{phraseDeviceSession, NeedLoginPolicy},
	{phraseAccountChanged, NeedAccount},
}

// phraseServed begins what `claude remote-control` prints when it is refused
// because its folder is held as served by another run: "a terminal `claude
// remote-control`" (seen on 2.1.352, 2026-12-24, for 172 to 252 s after the
// way the folder's environment is kept changed) or "another Claude Code" (in
// the same version's program file). The refused run ends by itself within
// about a minute, exit 69.
const phraseServed = "This folder is already served by "

// ServedLine is the line by which Claude Code refused a run that has not
// registered, as the folder is held as served; "" when it did not.
func ServedLine(output []byte) string {
	if ConnectedOnce(output) {
		return ""
	}
	for _, l := range strings.Split(string(StripANSI(output)), "\n") {
		if strings.Contains(l, phraseServed) {
			return LastLine([]byte(l))
		}
	}
	return ""
}

// reasonOf finds a reason's text anywhere in a line of the service's output
// (DetectReason).
func reasonOf(line string) string {
	for _, p := range reasonPhrases {
		if strings.Contains(line, p.phrase) {
			return p.reason
		}
	}
	return ""
}

// reasonOfMessage reads a reason from a message of the service's own debug
// log: only when the message is the reason's text, or "Error: " and the text
// (the form the service prints it in, a captured run). No real
// debug log of 2.1.328 holds one (the trust refusal of
// a captured run went to the output only), so the match stays
// this narrow.
func reasonOfMessage(msg string) string {
	msg = strings.TrimPrefix(msg, ErrorLead)
	for _, p := range reasonPhrases {
		if strings.HasPrefix(msg, p.phrase) {
			return p.reason
		}
	}
	return ""
}

// DetectReason looks for a reason a person must handle in a service's output
// and returns the newest one, or "". Text before the last "Connected" status
// line belongs to an earlier, successful run and is ignored. The keeper's
// ring buffers keep earlier runs' output too, so callers should pass the
// output of the run that ended.
func DetectReason(output []byte) string {
	reason := ""
	for _, l := range strings.Split(string(StripANSI(output)), "\n") {
		if kind, _ := classify(l); kind == KindConnected {
			reason = ""
			continue
		}
		if r := reasonOf(l); r != "" {
			reason = r
		}
	}
	return reason
}

// outputLineMax bounds the line of a service's output an event quotes.
const outputLineMax = 300

// LastLine is the last line of a run's output that holds text, without
// terminal codes, as an event quotes it; "" when none.
func LastLine(output []byte) string {
	lines := strings.Split(string(StripANSI(output)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.Join(strings.Fields(lines[i]), " "); l != "" {
			if r := []rune(l); len(r) > outputLineMax {
				l = string(r[:outputLineMax-1]) + "…"
			}
			return l
		}
	}
	return ""
}

// ConnectedOnce reports whether the run printed a connected status line.
func ConnectedOnce(output []byte) bool {
	for _, l := range StatusLines(output) {
		if l.Kind == KindConnected {
			return true
		}
	}
	return false
}
