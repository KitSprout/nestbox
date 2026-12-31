package manifest

// Interface 2: what its manifest has that interface 1 does not, or has in
// another form. The rest is read by the same functions for both.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"nestbox/internal/schedule"
	"nestbox/internal/textfmt"
)

// ChannelStdio is the channel of a service: envelopes on its standard input
// and output.
const ChannelStdio = "stdio"

// WindowMax is the most items a service with a channel may have at once.
//
//nestbox:fixed ext_window_max
const WindowMax = 32

// The states an item of the kind state tells, and those of an event.
const (
	StateUnclaimed = "unclaimed"
	StateUnread    = "unread"
	StateRead      = "read"
	StateExpired   = "expired"
	StateDeleted   = "deleted"
	StateOpen      = "open"
	StateClosed    = "closed"
)

// MessageStates are the states of a message that an extension can take, and
// EventStates those of an event.
var (
	MessageStates = []string{StateUnclaimed, StateUnread, StateRead, StateExpired, StateDeleted}
	EventStates   = []string{StateOpen, StateClosed}
)

// Scheme is a kind of target an extension registers: person, whose targets are
// written person:<name>.
type Scheme struct {
	Scheme string `json:"scheme"`
	// Names say what the targets are, singular and plural.
	Names   []string `json:"names"`
	Folders bool     `json:"folders,omitempty"`
}

// ownSchemes are the words before a colon that nestbox uses itself.
var ownSchemes = []string{"session", "folder", "entry", "extension", "nestbox", "schedule", "run"}

// schemeHost is the scheme of an extension that links hosts, the only one whose
// targets have folders.
const schemeHost = "host"

// Fetch is a program nestbox runs at set times, to look for messages.
type Fetch struct {
	Timing  schedule.Schedule `json:"timing"`
	Run     []string          `json:"run"`
	Timeout time.Duration     `json:"timeout,omitempty"` // 0: ItemTimeout
}

// Health is a program that says whether the extension works.
type Health struct {
	Run     []string      `json:"run"`
	Timeout time.Duration `json:"timeout,omitempty"` // 0: QueryTimeout
}

// Page is a page of the extension's own. Its URL may hold {settings.<key>}; it is
// "" where the service says the address on its channel.
type Page struct {
	URL string `json:"url,omitempty"`
}

// optional reads the capabilities the extension can do without, and takes those
// this nestbox does not know out of the manifest's unknown fields.
func (p *parser) optional(m *Manifest, top map[string]json.RawMessage, unknown []string) []string {
	for _, name := range p.texts(top["optional"], "optional") {
		if slices.Contains(p.can, name) {
			continue
		}
		p.can = append(p.can, name)
		_, there := top[name]
		switch {
		case slices.ContainsFunc(capabilities, func(c capability) bool { return c.of.Name == name }):
			if !there {
				m.Notes = append(m.Notes, fmt.Sprintf("optional names %s, which the manifest does not have", name))
			}
		case slices.Contains(part("").Names(), name):
			m.Notes = append(m.Notes, fmt.Sprintf("optional names %s, which is no capability and cannot be left out", name))
		default:
			m.Skipped = append(m.Skipped, name)
		}
	}
	return slices.DeleteFunc(unknown, func(k string) bool { return slices.Contains(m.Skipped, k) })
}

// interface2 reads the capabilities of a manifest of interface 2 and judges them
// together.
func (p *parser) interface2(m *Manifest, top map[string]json.RawMessage) {
	if _, page := top["page"]; page {
		if _, ok := m.Command("open"); ok {
			p.bad(`command "open": open is nestbox's own word for an extension with a page`)
		}
	}
	wrong := map[string]bool{} // the capabilities that have problems of their own
	for _, c := range capabilities {
		raw, ok := top[c.of.Name]
		if !ok {
			continue
		}
		q := &parser{}
		q.capability(c.of.Name, raw, m)
		if q.newer > 0 && slices.Contains(p.can, c.of.Name) {
			m.skip(c)
			continue
		}
		p.problems, wrong[c.of.Name] = append(p.problems, q.problems...), len(q.problems) > 0
	}
	p.together(m, wrong)
	if len(p.problems) > 0 {
		return
	}
	for _, c := range capabilities {
		if !c.has(m) || c.waits == nil {
			continue
		}
		switch waits := c.waits(m); {
		case len(waits) == 0:
		case slices.Contains(p.can, c.of.Name):
			m.skip(c)
		default:
			m.NotRun = append(m.NotRun, waits...)
		}
	}
	if _, there := top[StandIn]; there && StandIn != "" {
		m.NotRun = append(m.NotRun, StandIn)
	}
	p.together(m, nil) // what was passed over takes with it what cannot be without it
	if len(p.problems) > 0 {
		return
	}
	if len(m.Commands) > 0 || m.Service != nil || m.Messages != nil || m.Report != nil || m.Fetch != nil {
		return
	}
	if len(m.Skipped) > 0 {
		p.bad("nothing is left of it: there is no command, no service, no messages, no report and no fetch, and this version of nestbox passes over %s", AndList(m.Skipped))
		return
	}
	p.bad("there is no command, no service, no messages, no report and no fetch")
}

// skip passes over a capability.
func (m *Manifest) skip(c capability) {
	c.drop(m)
	m.Skipped = append(m.Skipped, c.of.Name)
}

// together holds each capability against the others. One that cannot be without
// one that was passed over is passed over too, where the extension can do
// without it. One that is wrong by itself, or needs one that is, is not judged.
func (p *parser) together(m *Manifest, wrong map[string]bool) {
	for _, c := range capabilities {
		if !c.has(m) || c.why == nil || wrong[c.of.Name] || wrong[c.needs] {
			continue
		}
		why := c.why(m)
		switch {
		case why == "":
		case slices.Contains(m.Skipped, c.needs) && slices.Contains(p.can, c.of.Name):
			m.skip(c)
		case slices.Contains(m.Skipped, c.needs):
			p.bad("%s; this version of nestbox passes over %s", why, c.needs)
		default:
			p.bad("%s", why)
		}
	}
}

// capability reads one capability into m.
func (p *parser) capability(name string, raw json.RawMessage, m *Manifest) {
	f, unknown := p.object(raw, name, part(name).Names()...)
	if f == nil {
		return
	}
	for _, k := range unknown {
		p.unknown("the field %q of %s", k, name)
	}
	switch name {
	case "messages":
		m.Messages = &Messages{Send: strings.Join(strings.Fields(p.filled(f, "send", name)), " ")}
		for i, raw := range p.list(f["subscribe"], "messages.subscribe") {
			m.Messages.Subscribe = append(m.Messages.Subscribe, p.take2(raw, i, m))
		}
		if m.Messages.Send == "" && len(m.Messages.Subscribe) == 0 && len(p.problems) == 0 {
			p.bad("messages has neither send, one line that says what the extension sends, nor subscribe, what it takes")
		}
	case "inbox":
		m.Inbox = p.inbox2(f)
	case "fetch":
		m.Fetch = &Fetch{Timing: p.timing(f)}
		m.Fetch.Run, m.Fetch.Timeout = p.program(f, name)
	case "report":
		m.Report = &Reporting{}
		m.Report.Run, m.Report.Timeout = p.programIf(f, name)
		p.every(m.Report, f, name)
	case "service":
		m.Service = &Service{Without: p.filled(f, "without", name)}
		m.Service.Run, _ = p.program(f, name)
		p.channel(m, f)
	case "health":
		m.Health = &Health{}
		m.Health.Run, m.Health.Timeout = p.program(f, name)
	case "page":
		m.Page = &Page{URL: p.address(f, m)}
	}
}

// filled reads a text of one line that is not empty where it is there.
func (p *parser) filled(f map[string]json.RawMessage, field, of string) string {
	raw, ok := f[field]
	if !ok {
		return ""
	}
	n := len(p.problems)
	s := strings.TrimSpace(p.text(raw, field+" of "+of))
	if s == "" && len(p.problems) == n {
		p.bad("%s of %s must not be empty", field, of)
	}
	return s
}

// programIf is program for an entry whose run can be left out.
func (p *parser) programIf(f map[string]json.RawMessage, at string) ([]string, time.Duration) {
	if _, ok := f["run"]; ok {
		return p.program(f, at)
	}
	return nil, p.timeout(f, at)
}

// some reads a text or a list of texts that is not empty where it is there.
func (p *parser) some(f map[string]json.RawMessage, field, at string) []string {
	raw, ok := f[field]
	if !ok {
		return nil
	}
	n := len(p.problems)
	out := p.oneOrMore(raw, field+" of "+at)
	if len(out) == 0 && len(p.problems) == n {
		p.bad("%s of %s must not be empty", field, at)
	}
	return out
}

// take2 reads one entry of messages.subscribe.
func (p *parser) take2(raw json.RawMessage, i int, m *Manifest) Take {
	at := fmt.Sprintf("entry %d of messages.subscribe", i+1)
	f, unknown := p.object(raw, at, part("messages.subscribe").Names()...)
	if f == nil {
		return Take{}
	}
	for _, k := range unknown {
		p.unknown("the field %q of %s", k, at)
	}
	t := Take{Kind: p.filled(f, "kind", at)}
	t.Run, t.Timeout = p.programIf(f, at)
	switch t.Kind {
	case TakesMessage, TakesReply, TakesState, TakesEvent:
	case "":
		if _, ok := f["kind"]; !ok {
			p.bad("%s has no kind: message, reply, state or event", at)
		}
		return t
	case TakesStatus:
		p.newer++
		p.bad("the kind %q of %s is one of interface 1; since interface 2 the kind %s tells how a message ended", t.Kind, at, TakesState)
		return t
	default:
		p.unknown("the kind %q of %s", t.Kind, at)
		return t
	}
	only := func(field, kinds string, takes bool) bool {
		_, ok := f[field]
		if ok && !takes {
			p.bad("%s: %s goes with the kind %s, not with %s", at, field, kinds, t.Kind)
		}
		return ok && takes
	}
	event, written := t.Kind == TakesEvent, t.Kind == TakesMessage || t.Kind == TakesReply
	if only("from", "message or reply", written) {
		t.From = p.some(f, "from", at)
	}
	if only("label", "message or reply", written) {
		t.Label = p.some(f, "label", at)
	}
	if only("code", "event", event) {
		t.Code = p.some(f, "code", at)
		p.codes(t.Code, at, m)
	} else if event {
		p.bad("%s has no code, the event codes it takes", at)
	}
	if only("state", "state or event", !written) {
		t.State = p.some(f, "state", at)
		takes := MessageStates
		if event {
			takes = EventStates
		}
		for _, s := range t.State {
			if !slices.Contains(takes, s) {
				p.unknown("the state %q of %s", s, at)
			}
		}
	} else if event {
		t.State = []string{StateOpen}
	}
	return t
}

// inbox2 reads what an inbox extension declares.
func (p *parser) inbox2(f map[string]json.RawMessage) *Inbox {
	in := &Inbox{}
	n := len(p.problems)
	for i, raw := range p.list(f["schemes"], "inbox.schemes") {
		s := p.scheme(raw, fmt.Sprintf("entry %d of inbox.schemes", i+1))
		if s.Scheme != "" && slices.ContainsFunc(in.Schemes, func(o Scheme) bool { return o.Scheme == s.Scheme }) {
			p.bad("inbox.schemes has the scheme %q twice", s.Scheme)
		}
		in.Schemes = append(in.Schemes, s)
	}
	if len(in.Schemes) == 0 && len(p.problems) == n {
		p.bad("inbox.schemes is missing: the kinds of target the extension registers, such as " +
			`{"scheme": "person", "names": ["person", "people"]}`)
	}
	if raw, ok := f["max_text_kb"]; ok {
		if json.Unmarshal(raw, &in.MaxTextKB) != nil || in.MaxTextKB < 1 {
			p.bad("inbox.max_text_kb must be a whole number of kilobytes, at least 1")
		}
	}
	for _, s := range p.texts(f["sender"], "inbox.sender") {
		if !slices.Contains(SenderFields, s) {
			p.unknown("the field %q in inbox.sender", s)
		}
		in.Sender = append(in.Sender, s)
	}
	return in
}

func (p *parser) scheme(raw json.RawMessage, at string) Scheme {
	f, unknown := p.object(raw, at, part("inbox.schemes").Names()...)
	if f == nil {
		return Scheme{}
	}
	for _, k := range unknown {
		p.unknown("the field %q of %s", k, at)
	}
	n := len(p.problems)
	s := Scheme{Scheme: p.text(f["scheme"], "scheme of "+at), Folders: p.flag(f["folders"], "folders of "+at)}
	switch {
	case len(p.problems) > n:
	case s.Scheme == "":
		p.bad("%s has no scheme, the word before the colon", at)
	case slices.Contains(ownSchemes, s.Scheme):
		p.bad("%s: the scheme %s is nestbox's own", at, s.Scheme)
	case len(s.Scheme) > wordMax || !nameForm.MatchString(s.Scheme):
		p.bad("%s: %q is not a scheme: it takes at most %d lower-case letters, digits and hyphens, a letter first", at, s.Scheme, wordMax)
	case s.Folders && s.Scheme != schemeHost:
		p.bad("%s: folders is for the scheme %s alone", at, schemeHost)
	}
	n = len(p.problems)
	s.Names = p.texts(f["names"], "names of "+at)
	if len(p.problems) == n && (len(s.Names) != 2 || slices.ContainsFunc(s.Names, func(w string) bool {
		words := len(strings.Fields(w))
		return words < 1 || words > 2
	})) {
		p.bad(`names of %s must be what its targets are, singular and plural, each in one or two words, such as ["person", "people"]`, at)
	}
	return s
}

// inboxLacks says which entries the messages of an inbox extension lack.
func (m *Manifest) inboxLacks() string {
	switch {
	case m.Messages == nil || !Takes(m.Messages.Subscribe, TakesMessage):
		return "inbox needs an entry of the kind message in messages.subscribe: what is sent to its targets"
	case m.Messages.Send != "" && !Takes(m.Messages.Subscribe, TakesReply):
		return "inbox needs an entry of the kind reply in messages.subscribe beside messages.send: the answers to what it brings in"
	}
	return ""
}

// timing reads when a program that looks for messages is run.
func (p *parser) timing(f map[string]json.RawMessage) schedule.Schedule {
	const at = "timing of fetch"
	raw, ok := f["timing"]
	if !ok {
		p.bad(`fetch has no timing, when its program is run, such as {"every": "30m"}`)
		return schedule.Schedule{}
	}
	t, unknown := p.object(raw, at, append(part("fetch.timing").Names(), string(schedule.At), string(schedule.Days), string(schedule.After))...)
	if t == nil {
		return schedule.Schedule{}
	}
	for _, k := range unknown {
		p.unknown("the field %q of %s", k, at)
	}
	table := map[string]any{}
	for k, raw := range t {
		if !strings.HasPrefix(k, "x-") && !slices.Contains(unknown, k) {
			var v any
			_ = json.Unmarshal(raw, &v)
			table[k] = v
		}
	}
	s, err := schedule.Read(table, schedule.Every, schedule.CatchUp)
	switch {
	case err != nil:
		p.bad("%s: %v", at, err)
	case s.Every < ReportFloor:
		p.bad("%s: the shortest interval is %s", at, textfmt.Span(ReportFloor))
	}
	return s
}

// channel reads the channel of the service, which m has.
func (p *parser) channel(m *Manifest, f map[string]json.RawMessage) {
	s := m.Service
	switch s.Channel = p.filled(f, "channel", "service"); s.Channel {
	case "":
	case ChannelStdio:
		s.Window = 1
	default:
		p.unknown("the channel %q of service", s.Channel)
	}
	raw, ok := f["window"]
	if !ok {
		return
	}
	var n int
	if json.Unmarshal(raw, &n) != nil || n < 1 || n > WindowMax {
		p.bad("window of service must be a whole number from 1 to %d", WindowMax)
		return
	}
	if s.Channel == "" {
		m.Notes = append(m.Notes, "window of service counts only with a channel")
		return
	}
	s.Window = n
}

// settingIn is a setting's place in a page's address.
var settingIn = regexp.MustCompile(`\{settings\.([^{}]*)\}`)

// address reads the address of the extension's page.
func (p *parser) address(f map[string]json.RawMessage, m *Manifest) string {
	n := len(p.problems)
	s := p.filled(f, "url", "page")
	if s == "" || len(p.problems) > n {
		return ""
	}
	for _, in := range settingIn.FindAllStringSubmatch(s, -1) {
		set, ok := m.Setting(in[1])
		switch {
		case !ok:
			p.bad("url of page names the setting %q, which the manifest does not have", in[1])
		case set.Secret:
			p.bad("url of page names the setting %q, which is a secret", in[1])
		}
	}
	if len(p.problems) > n {
		return s
	}
	filled := settingIn.ReplaceAllString(s, "1")
	if strings.HasPrefix(s, "{settings.") {
		filled = "http://1" // the whole address, or its beginning, is a setting
	}
	if _, err := PageAddress(filled); err != nil || strings.Contains(s, " ") || strings.Contains(settingIn.ReplaceAllString(s, ""), "{settings.") {
		p.bad("url of page: %q is not an address, http://... or https://..., without a name or a password in it", s)
	}
	return s
}

// PageAddress reads the address of a page as it is given to a browser: one of the web, with
// no name and no password in it. Nothing else that a browser or the system opens is one.
func PageAddress(s string) (*url.URL, error) {
	const most = 2000
	if len(s) > most {
		return nil, fmt.Errorf("the address is longer than %d bytes", most)
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return nil, fmt.Errorf("%q is not an address, http://... or https://..., without a name or a password in it", s)
	}
	return u, nil
}

// AndList writes words as a sentence does: a, b and c.
func AndList(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// NotRunText says why nothing of the extension is run, "" when this nestbox runs
// all that it asks for.
func (m *Manifest) NotRunText() string {
	if len(m.NotRun) == 0 {
		return ""
	}
	return fmt.Sprintf("it asks for %s, which this version of nestbox does not run yet", AndList(m.NotRun))
}

// SkippedText names the capabilities passed over; "" when none was.
func SkippedText(skipped []string) string {
	if len(skipped) == 0 {
		return ""
	}
	return fmt.Sprintf("%s, which this version of nestbox does not run", AndList(skipped))
}
