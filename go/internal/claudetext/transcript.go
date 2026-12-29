package claudetext

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Synthetic is the model of an answer that Claude Code wrote itself.
const Synthetic = "<synthetic>"

const typeAnswer = "assistant"

// Reply is a model's answer on the main thread, as a line of Claude Code's
// transcript of a session records it.
type Reply struct {
	Model string
	At    time.Time
	Used  int64 // the tokens of its prompt: the session's context at that answer
	// CacheTTL is the prompt cache's lifetime the answer wrote with: one hour
	// if it wrote any one-hour tokens, else five minutes; 0 when it wrote none.
	CacheTTL time.Duration
}

// ParseReply reads a line of a transcript; ok is false for any but a model's
// answer on the main thread.
func ParseReply(line []byte) (r Reply, ok bool) {
	var l struct {
		Type        string    `json:"type"`
		IsSidechain bool      `json:"isSidechain"`
		Timestamp   time.Time `json:"timestamp"`
		Message     struct {
			Model string `json:"model"`
			Usage *struct {
				Input         int64 `json:"input_tokens"`
				CacheCreation int64 `json:"cache_creation_input_tokens"`
				CacheRead     int64 `json:"cache_read_input_tokens"`
				// Writes, by the lifetime the request gave the cache.
				Writes *struct {
					Hour    int64 `json:"ephemeral_1h_input_tokens"`
					Minutes int64 `json:"ephemeral_5m_input_tokens"`
				} `json:"cache_creation"`
			} `json:"usage"`
		} `json:"message"`
	}
	if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &l) != nil {
		return Reply{}, false
	}
	u := l.Message.Usage
	if l.Type != typeAnswer || l.IsSidechain || u == nil || l.Message.Model == "" || l.Message.Model == Synthetic {
		return Reply{}, false
	}
	r = Reply{Model: l.Message.Model, At: l.Timestamp, Used: u.Input + u.CacheCreation + u.CacheRead}
	switch w := u.Writes; {
	case w == nil:
	case w.Hour > 0:
		r.CacheTTL = time.Hour
	case w.Minutes > 0:
		r.CacheTTL = 5 * time.Minute
	}
	return r, true
}

// Title is a session's title, as a line of its transcript records it.
type Title struct {
	Text  string
	Given bool // by the user or a hook; else Claude Code made it
}

// ParseTitle reads a line of a transcript; ok is false when it records no title.
func ParseTitle(line []byte) (t Title, ok bool) {
	if !bytes.Contains(line, []byte(`-title"`)) {
		return Title{}, false
	}
	var rec struct {
		Type        string `json:"type"`
		CustomTitle string `json:"customTitle"`
		AITitle     string `json:"aiTitle"`
	}
	if json.Unmarshal(line, &rec) != nil {
		return Title{}, false
	}
	switch {
	case rec.Type == "custom-title" && rec.CustomTitle != "":
		return Title{Text: rec.CustomTitle, Given: true}, true
	case rec.Type == "ai-title" && rec.AITitle != "":
		return Title{Text: rec.AITitle}, true
	}
	return Title{}, false
}

// Prompt is a prompt of a session, as a line of its transcript records it.
type Prompt struct {
	Text     string // its text, or its text parts joined
	BySystem bool   // Claude Code sent it by itself, not the user
}

// ParsePrompt reads a line of a transcript; ok is false when it records no
// prompt.
func ParsePrompt(line []byte) (p Prompt, ok bool) {
	var r struct {
		Type         string `json:"type"`
		IsMeta       bool   `json:"isMeta"`
		PromptSource string `json:"promptSource"`
		Message      struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &r) != nil || r.Type != "user" {
		return Prompt{}, false
	}
	return Prompt{Text: messageText(r.Message.Content), BySystem: r.IsMeta || r.PromptSource == "system"}, true
}

// Is tells whether the record is that of the prompt the hook was given. Around a line
// that a local program wrote to the session Claude Code puts words of its own.
func (r Prompt) Is(prompt string) bool {
	if r.Text == prompt {
		return true
	}
	rest, ok := strings.CutPrefix(r.Text, SessionLead+"\n"+prompt)
	return ok && r.BySystem && (rest == "" || rest[0] == '\n')
}

// messageText is a message's content: a string, or its text parts joined.
func messageText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var parts []struct {
		Type, Text string
	}
	if json.Unmarshal(content, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// What a transcript's line says for the count of the tokens (ParseCountLine).
type (
	// SessionOwner: the organisation, by its id, whose the session is.
	SessionOwner struct{ Session, Organization string }
	// OwnAnswer: Claude Code itself answered; At is zero when the line has no
	// readable time.
	OwnAnswer struct{ At time.Time }
	// Call is one line of a call to a model; one call can have several, with
	// the same ID.
	Call struct {
		At                       time.Time
		ID, Session, Model       string
		Input, Output, CacheRead int64
		// CacheWrite1h is the part of CacheWrite that the cache keeps an hour.
		CacheWrite, CacheWrite1h int64
		Speed                    string // SpeedStandard or SpeedFast; "" when it is said in a form not known
		Searches                 int64  // on the web
	}
	// UnknownAnswer: an answer in a form that is not known; At is zero when it
	// has no readable time.
	UnknownAnswer struct {
		At  time.Time
		Why string
	}
)

// The speeds a call can say it was made at.
const (
	SpeedStandard = "standard"
	SpeedFast     = "fast"
)

const typeOwner = "session-owner"

// ParseOwner reads a line of a transcript; ok is false when it does not say whose a
// session is.
func ParseOwner(line []byte) (o SessionOwner, ok bool) {
	if !bytes.Contains(line, []byte(typeOwner)) {
		return SessionOwner{}, false
	}
	o, ok = ParseCountLine(line).(SessionOwner)
	return o, ok
}

// ParseCountLine reads a line of a transcript: SessionOwner, OwnAnswer, Call or
// UnknownAnswer; nil for any other line.
func ParseCountLine(b []byte) any {
	if !bytes.Contains(b, []byte(typeAnswer)) && !bytes.Contains(b, []byte(typeOwner)) {
		return nil
	}
	// A pointer tells a figure that is not there from a zero.
	type line struct {
		Type         string `json:"type"`
		SessionID    string `json:"sessionId"`
		Organization string `json:"organizationUuid"`
		Timestamp    string `json:"timestamp"`
		Message      struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Usage struct {
				Input  *int64 `json:"input_tokens"`
				Output *int64 `json:"output_tokens"`
				Read   *int64 `json:"cache_read_input_tokens"`
				Write  *int64 `json:"cache_creation_input_tokens"`
				// Writes parts Write by how long the cache keeps it.
				Writes struct {
					Hour int64 `json:"ephemeral_1h_input_tokens"`
				} `json:"cache_creation"`
				// Only the cost needs these: in another form they fail no count.
				Speed any             `json:"speed"`
				Tools json.RawMessage `json:"server_tool_use"`
			} `json:"usage"`
		} `json:"message"`
	}
	var l line
	// bad says a field has another type than is known.
	bad := json.Unmarshal(b, &l)
	var form *json.UnmarshalTypeError
	if bad != nil && !errors.As(bad, &form) {
		return nil // not a whole record
	}
	switch l.Type {
	case typeOwner:
		return SessionOwner{Session: l.SessionID, Organization: l.Organization}
	case typeAnswer:
	default:
		return nil
	}
	u := l.Message.Usage
	at, err := time.Parse(time.RFC3339Nano, l.Timestamp)
	switch {
	case l.Message.Model == Synthetic:
		return OwnAnswer{At: at}
	case bad != nil:
		return UnknownAnswer{at, bad.Error()}
	case err != nil:
		return UnknownAnswer{at, "an answer without a time"}
	case l.Message.ID == "" || l.SessionID == "" || l.Message.Model == "":
		return UnknownAnswer{at, "an answer without its id, session or model"}
	case u.Input == nil || u.Output == nil || u.Read == nil || u.Write == nil:
		return UnknownAnswer{at, "an answer without a figure"}
	}
	c := Call{At: at, ID: l.Message.ID, Session: l.SessionID, Model: l.Message.Model,
		Input: *u.Input, Output: *u.Output, CacheRead: *u.Read, CacheWrite: *u.Write, CacheWrite1h: min(u.Writes.Hour, *u.Write)}
	c.Speed, _ = u.Speed.(string)
	if len(u.Tools) > 0 {
		var tools struct {
			Searches int64 `json:"web_search_requests"`
		}
		if json.Unmarshal(u.Tools, &tools) != nil {
			c.Speed = ""
		}
		c.Searches = tools.Searches
	}
	return c
}

// Rates are prices in US dollars: of a million tokens, and of one web search.
// One that is not there is nil.
type Rates struct {
	Input        *float64 `json:"inputTokens"`
	Output       *float64 `json:"outputTokens"`
	CacheWrite5m *float64 `json:"promptCacheWriteTokens"`
	CacheWrite1h *float64 `json:"promptCacheWrite1hTokens"`
	CacheRead    *float64 `json:"promptCacheReadTokens"`
	Search       *float64 `json:"webSearchRequests"`
}

// ModelPrices are the prices of one model.
type ModelPrices struct {
	Rates
	Fast *Rates `json:"fast"` // of the fast mode
	Long *struct {
		Rates
		Above *int64 `json:"abovePromptTokens"`
	} `json:"longPrompt"` // of a call whose prompt is above so many tokens
}

// ParsePrices reads the prices in Claude Code's global state file, by the
// model's id. A model whose prices have another form is left out.
func ParsePrices(b []byte) (map[string]ModelPrices, error) {
	var file struct {
		Models map[string]json.RawMessage `json:"additionalModelCostsCache"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		return nil, fmt.Errorf("the prices have a form that is not known: %w", err)
	}
	if file.Models == nil {
		return nil, errors.New("the file holds no prices")
	}
	out := map[string]ModelPrices{}
	for id, raw := range file.Models {
		var m ModelPrices
		if json.Unmarshal(raw, &m) == nil {
			out[id] = m
		}
	}
	return out, nil
}

// HasPrices tells whether Claude Code's global state file has the prices in the form
// known; untold where it has none, as before the first use.
func HasPrices(b []byte) Has {
	models, ok := fieldsOf(b)["additionalModelCostsCache"]
	if !ok || string(models) == "null" || string(models) == "{}" {
		return HasUntold
	}
	prices, err := ParsePrices(b)
	for _, p := range prices {
		if p.Input != nil && p.Output != nil {
			return HasIt
		}
	}
	if err != nil && fieldsOf(b) == nil {
		return HasUntold
	}
	return HasNot
}

// HasRecords tells whether the lines of a transcript have a record in a form known;
// untold where no line is a record at all.
func HasRecords(lines [][]byte) Has {
	out := HasUntold
	for _, l := range lines {
		if fieldsOf(l) == nil {
			continue
		}
		_, reply := ParseReply(l)
		_, title := ParseTitle(l)
		_, prompt := ParsePrompt(l)
		_, owner := ParseOwner(l)
		if reply || title || prompt || owner {
			return HasIt
		}
		out = HasNot
	}
	return out
}
