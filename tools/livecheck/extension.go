package main

// Messages in both directions between an extension and a folder. The run
// writes an extension of its own, adds it in the menu so that it sends to the
// work folder and its messages come in there at the next turn, and sends with
// it. When one of its messages is marked read, nestbox runs its program
// with that: the program first says that the outside is away, so the item
// waits to be tried again, and then takes it. None of this needs a model
// turn; turn 7 has a session send to the extension.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	extName = "livecheck"
	// extHead is what its manifest begins with, up to its brief.
	extHead = `"interface": 1, "name": "` + extName + `", "version": "1.0.0", "brief": "the live check's own extension"`

	extAddress = "extension:" + extName
	// noticeText is the message the extension sends; it comes into the first
	// turn of a session of the work folder, which is turn 4.
	noticeText, noticeID = "live-check-notice", "notice-1"
	// endedText is the message that is marked read.
	endedText, endedID = "live-check-ended", "notice-2"
	// jobText is what turn 7 sends to the extension, donePrefix how its
	// program's answer starts.
	jobText, donePrefix = "live-check-job", "live-check-done: "
)

// The keys of the menu, which starts on the row that adds: up to the folders
// it sends to, the second of which is work, then its messages come in at the
// next turn, then back to the row that adds.
const (
	keyUp, keyDown, keyEnter = "\x1b[A", "\x1b[B", "\r"
	extKeys                  = keyUp + keyUp + keyUp + keyUp + keyEnter + keyDown + " " + keyEnter +
		keyDown + keyEnter + keyDown + keyEnter + keyDown + keyDown + keyDown + keyEnter
)

// extFiles are the extension's files by name. Its program keeps what it is
// given and answers a message; it does nothing with another data location, so
// that it never reaches the owner's nestbox.
func (l *live) extFiles() map[string]string {
	return map[string]string{
		"nestbox-extension.json": `{
  ` + extHead + `,
  "messages": {
    "send": "words of the live check",
    "subscribe": [ { "kind": "message", "run": ["./take.sh"] }, { "kind": "status", "run": ["./take.sh"] } ]
  }
}
`,
		"take.sh": `#!/bin/sh
set -eu
[ "${` + dataHomeVar + `-}" = ` + shellQuote(l.p.DataHome) + ` ] || { echo "error: another data location: ${` + dataHomeVar + `-}" >&2; exit 1; }
[ ! -e ` + shellQuote(l.p.Away) + ` ] || { echo "error: the outside is away" >&2; exit 6; }
item=` + shellQuote(l.p.Items) + `/$NESTBOX_EXT_ITEM_ID
cat >"$item.new"
printf '%s\n%s\n' "$NESTBOX_EXT_CALLER" "$(pwd -P)" >"$item.run"
mv "$item.new" "$item.json"
if [ "$NESTBOX_EXT_ITEM_KIND" = message ]; then
  ` + shellQuote(l.p.Bin) + ` api send --reply-to "$NESTBOX_EXT_ITEM_ID" --text "` + donePrefix + `$NESTBOX_EXT_ITEM_TEXT"
fi
`,
	}
}

// writeExtension writes them, before install.
func (l *live) writeExtension() []string {
	for name, text := range l.extFiles() {
		if err := os.WriteFile(filepath.Join(l.p.Ext, name), []byte(text), 0o700); err != nil {
			return []string{"writing the extension: " + err.Error()}
		}
		l.printf("wrote %s\n", filepath.Join(l.p.Ext, name))
	}
	return nil
}

// extensionSteps add the extension, send with it and have it told how a
// message ended.
func (l *live) extensionSteps() []step {
	var first []step
	if l.cfg.From == "" {
		first = l.extensionStart()
		first[0].check, first[1].check = (*live).afterExtensionAdd, (*live).afterNotice
	}
	return append(first, []step{
		{name: "the same message again", args: extSend(noticeID, noticeText), check: (*live).afterNotice},
		{name: "the extension sends where it may not", action: (*live).sendRefused,
			plan: []string{l.p.Bin + " api send --from " + extName + " --to " + entryName + " --text " + endedText + ": exit 3"}},
		{name: "the extension is told of a message marked read", action: (*live).toldOfTheEnd,
			plan: []string{
				"write " + l.p.Away + ", with which the extension's program ends with 6",
				l.p.Bin + " " + join(extSend(endedID, endedText)),
				l.p.Bin + " inbox mark <its id> read",
				"wait until inbox --json gives the item for " + extAddress + " with next retry",
				"remove " + l.p.Away + "; " + l.p.Bin + " extensions update " + extName + "  [terminal], which has it tried at once",
				"wait until the program has kept the item under " + l.p.Items + ", before the time of its own next try, and check it",
			}},
	}...)
}

// extensionStart adds the extension and sends its first message. With --from
// the older version runs both, and what they left is checked after the update.
func (l *live) extensionStart() []step {
	return []step{
		{name: "add the extension " + extName, args: []string{"extensions", "add", l.p.Ext}, terminal: true, stop: true, keys: extKeys},
		{name: "the extension sends to " + workName, args: extSend(noticeID, noticeText)},
	}
}

// extSend sends a message to the work folder: without a folder it would be of none.
func extSend(id, text string) []string {
	return []string{"api", "send", "--from", extName, "--to", workName, "--id", id, "--text", text}
}

// removeExtension takes the extension away; its folder stays.
func (l *live) removeExtension() step {
	return step{name: "remove the extension " + extName, args: []string{"extensions", "remove", extName}, terminal: true,
		check: (*live).afterExtensionRemove}
}

type extensionsDoc struct {
	Extensions []struct {
		Name   string `json:"name"`
		State  string `json:"state"`
		Reason string `json:"reason"`
	} `json:"rows"`
}

// extensionState is the extension's state and reason; "" when it is not
// listed.
func (l *live) extensionState() (state, reason string, problems []string) {
	r, out := l.call(false, "extensions", "--json")
	var d extensionsDoc
	if !ended(r) {
		return "", "", out
	}
	if err := json.Unmarshal([]byte(r.Stdout), &d); err != nil {
		return "", "", append(out, "extensions --json did not read: "+err.Error())
	}
	for _, x := range d.Extensions {
		if x.Name == extName {
			return x.State, x.Reason, out
		}
	}
	return "", "", out
}

// takesFrom says whether a folder's delivery list has an item for the
// messages of address.
func (f folderRow) takesFrom(address string) bool {
	for _, it := range f.Deliver {
		if t, ok := it.(map[string]any); ok && t["from"] == address {
			return true
		}
	}
	return false
}

// workTakesIt: whether the work folder's delivery list names the extension.
func (l *live) workTakesIt(want bool) []string {
	r, out := l.call(false, "folders", "--json")
	if !ended(r) {
		return out
	}
	d, err := parseFolders(r.Stdout)
	if f, ok := d.find(workName); err != nil || !ok || f.takesFrom(extAddress) != want {
		out = append(out, fmt.Sprintf("folders --json: %s has the delivery list %v; an item for %s expected: %v", workName, f.Deliver, extAddress, want))
	}
	return out
}

func (l *live) afterExtensionAdd(Result) []string {
	state, reason, out := l.extensionState()
	if state != "ok" {
		out = append(out, fmt.Sprintf("the extension is %s, not ok: %s", orNone(state), orNone(reason)))
	}
	return append(out, l.workTakesIt(true)...)
}

func (l *live) afterExtensionRemove(Result) []string {
	state, _, out := l.extensionState()
	if state != "" {
		out = append(out, "the extension is still listed, as "+state)
	}
	out = append(out, l.workTakesIt(false)...)
	if _, err := os.Stat(filepath.Join(l.p.Ext, "take.sh")); err != nil {
		out = append(out, "the extension's own folder was touched: "+err.Error())
	}
	return out
}

// inboxOf reads and records an inbox list.
func (l *live) inboxOf(args ...string) (inboxDoc, []string) {
	r, out := l.call(false, append([]string{"inbox"}, args...)...)
	if !ended(r) {
		return inboxDoc{}, out
	}
	d, err := parseInbox(r.Stdout)
	if err != nil {
		out = append(out, "inbox --json did not read: "+err.Error())
	}
	return d, out
}

// next is what nestbox does next with a message, "" when it waits for a
// query.
func (m messageRow) next() string {
	if m.Next == nil {
		return ""
	}
	return m.Next.What
}

// afterNotice: the inbox of work holds the extension's message once, however
// often it was sent, and it comes in at the next turn.
func (l *live) afterNotice(Result) []string {
	d, out := l.inboxOf("--folder", workName, "--verbose", "--json")
	n := 0
	for _, m := range d.Messages {
		if m.Text != noticeText {
			continue
		}
		n++
		if m.From != extAddress || m.State != "unread" || m.next() != "next_turn" {
			out = append(out, fmt.Sprintf("the message %s is from %s, %s, next %s; expected %s, unread, next_turn",
				m.ID, orNone(m.From), m.State, orNone(m.next()), extAddress))
		}
	}
	if n != 1 {
		out = append(out, fmt.Sprintf("the inbox of %s holds %d messages %s, not one", workName, n, noticeText))
	}
	return out
}

func (l *live) sendRefused() []string {
	_, out := l.refused("api", "send", "--from", extName, "--to", entryName, "--text", endedText)
	return out
}

// itemRead is an item as nestbox gave it to the extension's program.
type itemRead struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Text        string `json:"text"`
	From        string `json:"from"`
	State       string `json:"state"`
	SourceMsgID string `json:"source_msg_id"`
	// Caller and Dir are the program's NESTBOX_EXT_CALLER and working folder.
	Caller, Dir string `json:"-"`
}

// readItem reads what the program kept of an item; false: nothing yet.
func (l *live) readItem(id string) (itemRead, bool) {
	var it itemRead
	b, err := os.ReadFile(filepath.Join(l.p.Items, id+".json"))
	if err != nil || json.Unmarshal(b, &it) != nil {
		return it, false
	}
	b, _ = os.ReadFile(filepath.Join(l.p.Items, id+".run"))
	it.Caller, it.Dir, _ = strings.Cut(strings.TrimSpace(string(b)), "\n")
	return it, true
}

// ranByItself: nestbox itself ran the program, in the extension's data
// folder.
func (l *live) ranByItself(it itemRead) []string {
	if want := realPath(filepath.Join(l.p.Data, "extensions", extName, "data")); it.Caller != "nestbox" || realPath(it.Dir) != want {
		return []string{fmt.Sprintf("the program ran for %s in %s; expected nestbox, in %s", orNone(it.Caller), orNone(it.Dir), want)}
	}
	return nil
}

func (l *live) toldOfTheEnd() []string {
	if err := os.WriteFile(l.p.Away, nil, 0o600); err != nil {
		return []string{err.Error()}
	}
	defer os.Remove(l.p.Away)
	r, out := l.call(false, extSend(endedID, endedText)...)
	if !ended(r) {
		return out
	}
	d, p := l.inboxOf("--folder", workName, "--verbose", "--json")
	out = append(out, p...)
	id := ""
	for _, m := range d.Messages {
		if m.Text == endedText {
			id = m.ID
		}
	}
	if id == "" {
		return append(out, "the inbox of "+workName+" does not hold "+endedText)
	}
	r, p = l.call(false, "inbox", "mark", id, "read")
	if out = append(out, p...); !ended(r) {
		return out
	}

	item, retryAt := "", time.Time{}
	p = l.pollFor("the item for "+extAddress+" waits to be tried again", func() (bool, string) {
		r := l.nestbox(l.context(), false, false, false, "inbox", "--verbose", "--json")
		d, _ := parseInbox(r.Stdout)
		for _, m := range d.Messages {
			if m.Kind == "state" && m.To == extAddress && m.ReplyTo == id {
				item = m.ID
				if m.Next != nil && m.Next.At != nil {
					retryAt = *m.Next.At
				}
				return m.next() == "retry", "next " + orNone(m.next())
			}
		}
		return false, "no such item"
	})
	if out = append(out, p...); item == "" {
		return out
	}
	if _, taken := l.readItem(item); taken {
		out = append(out, "the program took the item although the outside was away")
	}
	r, p = l.call(false, "inbox")
	if out = append(out, p...); ended(r) && !strings.Contains(r.Stdout, "retry ") {
		out = append(out, "inbox shows no retry in NEXT")
	}

	if err := os.Remove(l.p.Away); err != nil {
		return append(out, err.Error())
	}
	r, p = l.call(true, "extensions", "update", extName)
	if out = append(out, p...); !ended(r) {
		return out
	}
	var it itemRead
	p = l.pollFor("the program has the item", func() (ok bool, seen string) {
		r := l.nestbox(l.context(), false, false, false, "inbox")
		it, ok = l.readItem(item)
		return ok, "nothing kept; inbox: " + oneLine(r.Stdout, 300)
	})
	if out = append(out, p...); len(p) > 0 {
		return out
	}
	// nestbox tries again by itself at retryAt, so an item taken only then
	// does not show that the update had it tried.
	if now := l.clk.Now(); !now.Before(retryAt) {
		out = append(out, fmt.Sprintf("the item was taken at %s, not before its own next try at %s: the update did not have it tried at once",
			now.Format(time.TimeOnly), retryAt.Local().Format(time.TimeOnly)))
	}
	l.printf("the program was given: %+v\n", it)
	if it.ID != item || it.Kind != "status" || it.State != "done" || it.SourceMsgID != endedID {
		out = append(out, fmt.Sprintf("the program was given %+v; expected the status done of %s", it, endedID))
	}
	return append(out, l.ranByItself(it)...)
}

// --- turn 7

// turnAsksExtension: the session of work sent to the extension, whose
// program answered; the answer waits for that session's next turn. What the
// extension had sent before came in at the start of turn 4.
func (l *live) turnAsksExtension() []string {
	row, p := l.waitTurn(7, workName, l.workSession, l.messageFound([]string{"inbox", "--all", "--verbose", "--json"},
		func(m messageRow) bool { return m.Text == jobText && m.To == extAddress }, jobText+" for "+extAddress))
	if p != nil {
		return p
	}
	var asked, answer messageRow
	p = l.pollFor("the extension's answer is in the inbox", func() (bool, string) {
		r := l.nestbox(l.context(), false, false, false, "inbox", "--all", "--verbose", "--json")
		d, _ := parseInbox(r.Stdout)
		for _, m := range d.Messages {
			if m.Text == jobText && m.To == extAddress {
				asked = m
			}
		}
		for _, m := range d.Messages {
			if asked.ID != "" && m.ReplyTo == asked.ID && m.From == extAddress {
				answer = m
			}
		}
		return answer.ID != "" && asked.State == "answered", fmt.Sprintf("the message %s is %s, its answer %s",
			orNone(asked.ID), orNone(asked.State), orNone(answer.ID))
	})
	d, out := l.inboxOf("--all", "--verbose", "--json")
	if out = append(out, p...); len(p) > 0 {
		return append(out, l.saidLine(row, l.p.Work))
	}
	if answer.Text != donePrefix+jobText || answer.To != str(row.Address) || answer.next() != "next_turn" {
		out = append(out, fmt.Sprintf("the answer %s is %q for %s, next %s; expected %q for %s, next_turn", answer.ID, answer.Text,
			orNone(answer.To), orNone(answer.next()), donePrefix+jobText, orNone(str(row.Address))))
	}
	it, ok := l.readItem(asked.ID)
	if !ok || it.Kind != "message" || it.Text != jobText || it.From != str(row.Address) {
		out = append(out, fmt.Sprintf("the program was given %+v; expected the message %s from %s", it, jobText, orNone(str(row.Address))))
	}
	out = append(out, l.ranByItself(it)...)
	return append(out, broughtIn(d, str(row.Address))...)
}

// broughtIn: the extension's message came whole into the session at the start
// of a turn, and is read.
func broughtIn(d inboxDoc, session string) []string {
	for _, m := range d.Messages {
		if m.Text != noticeText {
			continue
		}
		for _, s := range m.History {
			if s.What == "delivered" && s.By == session {
				if m.State != "read" {
					return []string{fmt.Sprintf("the message %s came in and is %s, not read", m.ID, m.State)}
				}
				return nil
			}
		}
		return []string{fmt.Sprintf("the message %s of the extension did not come into the session %s: it is %s", m.ID, session, m.State)}
	}
	return []string{"inbox --all does not list " + noticeText}
}

// nextStep is what nestbox does next with a message, as inbox --json gives
// it.
type nextStep struct {
	What string     `json:"action"`
	At   *time.Time `json:"at"`
}
