package program

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"nestbox/internal/core"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/reading"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

const (
	// wordMax is the most characters of a label and of a group's name.
	wordMax = 300
	// labelsMax is the most labels of a message.
	labelsMax = 50
	// ownIDMax is the most characters of an extension's own id of a message.
	ownIDMax = 1000
)

// send writes a message, or answers as at the first time where the very same request did.
func (s *Service) send(a asker, request string, b envelope.Send) (any, error) {
	if out, again, err := s.again(a, request, b.SourceMsgID, b.ReplyTo, b.Text); err != nil || again {
		return sent(out), err
	}
	m := s.message(a, request, b)
	if why, err := s.whose(a, &m); why != nil || err != nil {
		return nil, s.refused(m, why, err)
	}
	if why := tidy(&m, s.c.Now()); why != nil {
		return nil, why
	}
	if why, err := s.where(a, &m); why != nil || err != nil {
		return nil, s.refused(m, why, err)
	}
	out, err := s.write(m)
	return sent(out), err
}

func sent(w Written) *envelope.Sent {
	return &envelope.Sent{MessageID: w.ID, Delivery: w.Delivery, Next: next(w.Next), Duplicate: w.Duplicate}
}

func next(n *extform.Next) *envelope.Next {
	if n == nil {
		return nil
	}
	out := &envelope.Next{Action: n.What}
	if n.At != nil {
		out.At = &envelope.Time{Time: n.At.UTC()}
	}
	return out
}

// message is what the request asks to be written, as from the extension itself.
func (s *Service) message(a asker, request string, b envelope.Send) Message {
	b.To = strings.TrimSpace(b.To)
	return Message{Extension: a.name, Request: request, Source: form.Source{Type: parties.SourceExtension, ID: a.name, Address: a.address()}, Send: b}
}

// again answers a request that wrote its message already: one with the same id that says
// the same. An id that a program uses anew for something else is no repetition.
func (s *Service) again(a asker, request, own, replyTo, text string) (out Written, is bool, err error) {
	err = s.c.Tx(func(tx *store.Tx) error {
		w, found, err := stored.ByRequest(tx, a.name, request)
		if err != nil || !found || w.OwnID != own || w.ReplyTo != replyTo || w.Body != text {
			return err
		}
		is = true
		out, err = s.side.Standing(tx, w.ID)
		return err
	})
	return out, is, err
}

// refused records that the message was not written, and is why: err where nestbox failed.
func (s *Service) refused(m Message, why *envelope.Error, err error) error {
	if err != nil {
		return err
	}
	switch why.Code {
	case envelope.BadArguments:
	case envelope.TargetUnknown:
		s.side.Refused(m, reasonTargetUnknown, why.Message)
	default:
		s.side.Refused(m, reasonNotAllowed, why.Message)
	}
	return why
}

// write passes the message on, and puts a refusal of the inbox's into the words of the
// contract.
func (s *Service) write(m Message) (Written, error) {
	out, err := s.side.Write(m)
	var r Refusal
	if !errors.As(err, &r) {
		return out, err
	}
	code := r.Why()
	switch code {
	case reasonSource:
		code = envelope.NotAllowed
	case reasonExtensionRemoved:
		return out, refuse(envelope.TargetUnknown, "whoever wrote %s cannot be reached any more; nothing was written", m.ReplyTo)
	case reasonTargetUnknown:
		if m.ReplyTo != "" {
			return out, refuse(envelope.TargetUnknown, "whoever wrote %s is not there any more; nothing was written", m.ReplyTo)
		}
	}
	return out, refuse(code, "%s", strings.TrimSuffix(r.Error(), "."))
}

// whose puts the target into the message whose message it is, where the extension says
// one of its own.
func (s *Service) whose(a asker, m *Message) (why *envelope.Error, err error) {
	no := func(code, format string, with ...any) (*envelope.Error, error) {
		return refuse(code, format, with...), nil
	}
	if m.From == "" && m.Sender == nil && m.Group == "" {
		return nil, nil
	}
	if a.Inbox == nil {
		return no(envelope.NotAllowed, "%s is no inbox extension: its manifest has no inbox, so it brings in nobody's message", a.name)
	}
	if m.From == "" {
		return no(envelope.BadArguments, "from is missing: sender and group say more of the target whose message it is")
	}
	at, ok := manifest.TargetOf(m.From)
	if !ok {
		return no(envelope.BadArguments, "from is no address of a target, such as person:amy")
	}
	scheme, declared := a.Inbox.Scheme(at.Scheme)
	switch {
	case !declared:
		return no(envelope.NotAllowed, "from: %s has no targets of the scheme %s", a.name, at.Scheme)
	case at.Extension != "" && at.Extension != a.name:
		return no(envelope.NotAllowed, "from: a target of another extension's")
	case at.Folder != "" && !scheme.Folders:
		return no(envelope.BadArguments, "from: a %s has no folders", scheme.Names[0])
	case !oneWord(at.Folder):
		return no(envelope.BadArguments, "from: the folder is one line of at most %d characters", wordMax)
	}
	name, err := manifest.TargetName(at.Name)
	if err != nil {
		return no(envelope.BadArguments, "from: %v", err)
	}
	at.Name, at.Extension = name, ""
	if others, err := s.anothers(a, at); err != nil || others {
		return refuse(envelope.NotAllowed, "from: %s is a target of another extension's", at.String()), err
	}
	m.Source = form.Source{Type: parties.SourcePerson, ID: name, Address: at.String()}
	m.Person = personOf(name, m.Sender)
	return nil, nil
}

// anothers says whether another extension registered the target, and this one did not.
func (s *Service) anothers(a asker, at manifest.TargetAddress) (is bool, err error) {
	err = s.c.Tx(func(tx *store.Tx) error {
		all, err := core.Extensions(s.c).Targets(tx)
		has := func(name string) bool {
			return slices.ContainsFunc(all[name], func(t extform.Target) bool { return t.Scheme == at.Scheme && t.Name == at.Name })
		}
		for _, x := range extapi.Inboxes(core.Extensions(s.c)) {
			is = is || x.Name != a.name && has(x.Name)
		}
		is = is && !has(a.name)
		return err
	})
	return is, err
}

// personOf is who wrote it as the message keeps it: what comes from outside is one line
// each, without what moves the text beside it, and has an end.
func personOf(name string, b *envelope.Sender) *form.Person {
	p := &form.Person{Name: name}
	if b == nil {
		return p
	}
	put := func(to **string, v string) {
		if v = ack.Cut(line(v)); v != "" {
			*to = &v
		}
	}
	put(&p.Title, b.Title)
	put(&p.AccountID, b.AccountID)
	put(&p.Mail, b.Mail)
	put(&p.Device, b.Device)
	put(&p.Host, b.Host)
	if b.SentAt != nil {
		put(&p.SentAt, b.SentAt.UTC().Format(time.RFC3339))
	}
	return p
}

// line is a text from outside in one line, without control characters and what turns the
// direction of the writing.
func line(s string) string {
	return form.OneLine(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), r == '\u2028', r == '\u2029':
			return ' '
		case unicode.Is(unicode.Bidi_Control, r):
			return -1
		}
		return r
	}, s))
}

// oneWord says whether a name from outside is one that can be shown and named as it is; an
// empty one is.
func oneWord(s string) bool {
	return s == "" || items.GroupName(s) && utf8.RuneCountInString(s) <= wordMax
}

// tidy checks what else the extension says of the message, and puts it into the form in
// which it is kept.
func tidy(m *Message, now time.Time) *envelope.Error {
	bad := func(format string, with ...any) *envelope.Error {
		return refuse(envelope.BadArguments, format, with...)
	}
	if strings.TrimSpace(m.Text) == "" {
		return bad("text is empty")
	}
	if !strings.ContainsAny(m.Title, "\n\r\v\f\u0085\u2028\u2029") { // one of two lines is refused as it is
		m.Title = line(m.Title)
	}
	if !oneWord(m.Group) {
		return bad("group is one line of at most %d characters, without a space at its ends", wordMax)
	}
	if id := m.SourceMsgID; utf8.RuneCountInString(id) > ownIDMax || strings.ContainsFunc(id, unicode.IsControl) {
		return bad("source_msg_id is one line of at most %d characters", ownIDMax)
	}
	var labels []string
	for _, l := range m.Labels {
		if l = line(l); utf8.RuneCountInString(l) > wordMax {
			return bad("labels: one has more than %d characters", wordMax)
		}
		if l != "" && !slices.Contains(labels, l) {
			labels = append(labels, l)
		}
	}
	if m.Labels = labels; len(labels) > labelsMax {
		return bad("labels: %d of them, more than %d", len(labels), labelsMax)
	}
	if e := m.ExpiresAt; e != nil {
		if e.At.IsZero() {
			e = &envelope.Moment{At: envelope.Time{Time: now.Add(time.Duration(e.After)).UTC()}}
		}
		if !e.At.After(now) {
			return bad("expires_at has passed")
		}
		m.ExpiresAt = e
	}
	return nil
}

// where finds out whom the message is for, and refuses what the extension may not write to.
// It is told of no folder and no session but those that the user chose for it: any other
// has the same refusal, whether it is there or not.
func (s *Service) where(a asker, m *Message) (why *envelope.Error, err error) {
	if m.ReplyTo != "" {
		return s.toWhoWrote(a, m)
	}
	m.May = func(t form.Target) bool { return t.Type == parties.TargetNone || s.may(a, t) }
	if m.To == "" {
		if !a.Sends {
			return refuse(envelope.NotAllowed, "the manifest of %s has no messages.send, so it only answers, and writes to a session that called it", a.name), nil
		}
		return nil, nil
	}
	_, why, err = s.reach(a, m.To)
	return why, err
}

// may says whether the extension may write to the target: a folder that the user chose for
// it, a session of one, or an open session that called one of its tools.
func (s *Service) may(a asker, t form.Target) bool {
	switch t.Type {
	case parties.TargetSession:
		return s.chosen(a, t.Folder) || s.side.Called(a.name, t.Session)
	case parties.TargetFolder, parties.TargetHost:
		return s.chosen(a, t.Folder)
	}
	return false
}

func (s *Service) chosen(a asker, folder string) bool {
	return a.Sends && slices.Contains(a.Folders, folder)
}

// reach is the target to, where the extension may write to it.
func (s *Service) reach(a asker, to string) (t parties.Resolved, why *envelope.Error, err error) {
	var w parties.World
	if err := s.c.Tx(func(tx *store.Tx) (err error) { w, err = parties.Look(s.c, tx); return }); err != nil {
		return t, nil, err
	}
	t, ok := parties.Resolve(s.c, w, to)
	if ok && !t.OtherHost && s.may(a, t.Target) {
		return t, nil, nil
	}
	if folder, in := sessionIn(w.Hosts, to); in && !ok && s.chosen(a, folder) {
		return t, refuse(envelope.TargetUnknown, "%s has no session %s", folder, short(to)), nil
	}
	return t, refuse(envelope.NotAllowed, "%s may not write to %s: 'nestbox extensions set %s' in a terminal chooses the folders it writes to", a.name, short(to), a.name), nil
}

// sessionIn is the folder of a session's address, as <folder>/<n> with a name of this host
// before it or without.
func sessionIn(hosts []string, to string) (folder string, is bool) {
	parts := strings.Split(to, "/")
	if len(parts) == 3 && slices.Contains(hosts, parts[0]) {
		parts = parts[1:]
	}
	return parts[0], len(parts) == 2 && !slices.Contains(hosts, parts[0])
}

// short is what a program wrote as a refusal repeats it.
func short(s string) string {
	const max = 80
	if r := []rune(line(s)); len(r) > max {
		return string(r[:max]) + "..."
	}
	return line(s)
}

// toWhoWrote sends an answer where the message came from that was for the extension.
func (s *Service) toWhoWrote(a asker, m *Message) (why *envelope.Error, err error) {
	err = s.c.Tx(func(tx *store.Tx) error {
		orig, refused, err := mine(tx, a, m.ReplyTo)
		switch {
		case err != nil || refused != nil:
			why = refused
			return err
		case orig.Source.Type == parties.SourceNestbox:
			why = refuse(envelope.NotAllowed, "%s is from nestbox itself, which takes no answer", m.ReplyTo)
		case orig.Source.Type == parties.SourceExtension:
			m.To = orig.Source.Address
		default:
			m.To = orig.Source.ID // of a target's the write path finds the extension that brought it in
		}
		return nil
	})
	m.May = func(form.Target) bool { return true }
	return why, err
}

// mine is a message that is for the extension, or for one of its targets. Of any other it is
// told that there is none.
func mine(tx *store.Tx, a asker, id string) (r stored.Record, why *envelope.Error, err error) {
	r, err = stored.Get(tx, id)
	if err != nil && !errors.Is(err, stored.ErrNoMessage) {
		return r, nil, err
	}
	if name, is := reading.Receiver(r); err != nil || !is || name != a.name {
		return stored.Record{}, refuse(envelope.NotFound, "no message %s is for %s", short(id), a.name), nil
	}
	return r, nil, nil
}
